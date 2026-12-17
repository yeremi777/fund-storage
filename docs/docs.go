package docs

import (
	_ "embed"
	"slices"
)

//go:embed openapi.yaml
var contract []byte

func Spec() []byte {
	return slices.Clone(contract)
}
