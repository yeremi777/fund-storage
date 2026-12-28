package config

import (
	"fmt"
	"strconv"
	"strings"
)

type Config struct {
	Database  Database
	Port      int
	BindHost  string
	JWTSecret []byte
}

type Database struct {
	URL      string
	Host     string
	Port     int
	Name     string
	User     string
	Password string
	SSLMode  string
}

func Load(lookup func(string) (string, bool)) (Config, error) {
	var c Config
	var err error
	if c.Database, err = LoadDatabase(lookup); err != nil {
		return Config{}, err
	}
	secret, _ := lookup("JWT_SECRET")
	if secret == "" {
		return Config{}, fmt.Errorf("JWT_SECRET is not set")
	}
	c.JWTSecret = []byte(secret)
	c.Port = 8080
	c.BindHost = "127.0.0.1"
	if value, ok := lookup("PORT"); ok {
		if c.Port, err = parsePort("PORT", value); err != nil {
			return Config{}, err
		}
		c.BindHost = "0.0.0.0"
	} else if value, ok := lookup("APP_PORT"); ok {
		if c.Port, err = parsePort("APP_PORT", value); err != nil {
			return Config{}, err
		}
	}
	return c, nil
}

func LoadDatabase(lookup func(string) (string, bool)) (Database, error) {
	completeFields := true
	for _, key := range []string{"DB_HOST", "DB_PORT", "DB_NAME", "DB_USERNAME", "DB_SSLMODE"} {
		if value, ok := lookup(key); !ok || value == "" {
			completeFields = false
			break
		}
	}
	if !completeFields {
		if url, ok := lookup("DATABASE_URL"); ok && url != "" {
			return Database{URL: url}, nil
		}
	}
	required := func(key string) (string, error) {
		value, ok := lookup(key)
		if !ok || value == "" {
			return "", fmt.Errorf("%s is not set", key)
		}
		return value, nil
	}
	var d Database
	var err error
	if d.Host, err = required("DB_HOST"); err != nil {
		return Database{}, err
	}
	port, err := required("DB_PORT")
	if err != nil {
		return Database{}, err
	}
	if d.Port, err = parsePort("DB_PORT", port); err != nil {
		return Database{}, err
	}
	if d.Name, err = required("DB_NAME"); err != nil {
		return Database{}, err
	}
	if d.User, err = required("DB_USERNAME"); err != nil {
		return Database{}, err
	}
	if d.SSLMode, err = required("DB_SSLMODE"); err != nil {
		return Database{}, err
	}
	d.Password, _ = lookup("DB_PASSWORD")
	return d, nil
}

func parsePort(key, value string) (int, error) {
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("%s must be a valid port", key)
	}
	return port, nil
}

func (d Database) DSN() string {
	if d.URL != "" {
		return d.URL
	}
	return fmt.Sprintf("host=%s port=%d dbname=%s user=%s password=%s sslmode=%s", quote(d.Host), d.Port, quote(d.Name), quote(d.User), quote(d.Password), quote(d.SSLMode))
}

func quote(value string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), `'`, `\'`) + "'"
}
