package outflows

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/formdata"
	"github.com/yeremi777/fund-storage/internal/httpx"
	"github.com/yeremi777/fund-storage/internal/proof"
)

type evidence struct {
	HasProof         bool    `json:"has_proof"`
	VerificationNote *string `json:"verification_note"`
}

type evidenceStore interface {
	Evidence(context.Context, string, string, string) (evidence, error)
	PayoutProof(context.Context, string, string, string) (proof.File, error)
}

func evidenceQuery(kind string, file bool) string {
	var columns string
	if file {
		columns = "p.mime,p.content"
	} else {
		columns = "p." + kind + "_id IS NOT NULL,r.verification_note"
	}
	query := "SELECT " + columns + " FROM " + kind + "s r LEFT JOIN " + kind + "_proofs p ON p." + kind + "_id=r.id WHERE r.id=$1"
	if kind != "expense" {
		query += " AND ($2='' OR r.member_id::text=$2)"
	}
	return query
}

func (r Repository) Evidence(ctx context.Context, kind, id, scope string) (evidence, error) {
	args := []any{id}
	if kind != "expense" {
		args = append(args, scope)
	}
	var e evidence
	err := r.pool.QueryRow(ctx, evidenceQuery(kind, false), args...).Scan(&e.HasProof, &e.VerificationNote)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return e, err
}

func (r Repository) PayoutProof(ctx context.Context, kind, id, scope string) (proof.File, error) {
	var f proof.File
	err := r.pool.QueryRow(ctx, evidenceQuery(kind, true)+" AND p."+kind+"_id IS NOT NULL", id, scope).Scan(&f.MIME, &f.Content)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return f, err
}

func (h Handler) registerEvidence(mux httpx.Mux, store evidenceStore) {
	for _, kind := range []string{"deposit", "expense", "refund", "withdrawal"} {
		mux.HandleFunc("GET /api/v1/"+kind+"s/{id}/evidence", h.require(func(w http.ResponseWriter, r *http.Request, u auth.User) {
			id := r.PathValue("id")
			if !formdata.IsUUID(id) {
				httpx.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Evidence was not found.")
				return
			}
			scope := u.ID
			if u.Role == auth.RoleAdmin {
				scope = ""
			}
			e, err := store.Evidence(r.Context(), kind, id, scope)
			if requestError(w, err) {
				return
			}
			w.Header().Set("Cache-Control", "private, no-store")
			writeJSON(w, false, e)
		}))
		if kind != "refund" && kind != "withdrawal" {
			continue
		}
		mux.HandleFunc("GET /api/v1/"+kind+"s/{id}/proof", h.require(func(w http.ResponseWriter, r *http.Request, u auth.User) {
			id := r.PathValue("id")
			if !formdata.IsUUID(id) {
				httpx.WriteError(w, http.StatusNotFound, "NOT_FOUND", "Proof was not found.")
				return
			}
			scope := u.ID
			if u.Role == auth.RoleAdmin {
				scope = ""
			}
			f, err := store.PayoutProof(r.Context(), kind, id, scope)
			if requestError(w, err) {
				return
			}
			w.Header().Set("Content-Type", f.MIME)
			w.Header().Set("Content-Length", strconv.Itoa(len(f.Content)))
			w.Header().Set("Content-Disposition", "attachment; filename=\""+kind+"-"+id+"."+proofExtensions[f.MIME]+"\"")
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = w.Write(f.Content)
		}))
	}
}
