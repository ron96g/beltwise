package secret

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

// EnvResolver is the local-development adapter (ADR-0132 §3): a ref resolves from the environment variable
// FACTORY_SECRET_<NAME>_<KEY>, then from an optional `.env` file. The real process environment always wins; the file
// only fills what the environment does not set. The namespace is ignored — a process has one environment.
type EnvResolver struct {
	lookup func(string) (string, bool)
	file   map[string]string
}

// NewEnvResolver loads envFile (skipped silently when it does not exist) into the lookup.
func NewEnvResolver(envFile string) (*EnvResolver, error) {
	r := &EnvResolver{lookup: os.LookupEnv}
	if envFile == "" {
		return r, nil
	}
	m, err := godotenv.Read(envFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return r, nil
		}
		return nil, fmt.Errorf("read env file %s: %w", envFile, err)
	}
	r.file = m
	return r, nil
}

// Secret returns the variable's value, or an error naming the variable (never a value) when it is unset.
func (r *EnvResolver) Secret(_ context.Context, ref Ref) (string, error) {
	if err := ref.Validate(); err != nil {
		return "", err
	}
	name := EnvVar(ref)
	lookup := r.lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if v, ok := lookup(name); ok && v != "" {
		return v, nil
	}
	if v := r.file[name]; v != "" {
		return v, nil
	}
	return "", fmt.Errorf("secret %q key %q is not set (env %s)", ref.Name, ref.Key, name)
}

// EnvVar is the variable a ref resolves from: FACTORY_SECRET_<NAME>_<KEY>, uppercased, non-alphanumerics → '_'.
func EnvVar(ref Ref) string {
	return "FACTORY_SECRET_" + envSegment(ref.Name) + "_" + envSegment(ref.Key)
}

func envSegment(s string) string {
	return strings.ToUpper(strings.Map(func(c rune) rune {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			return c
		default:
			return '_'
		}
	}, s))
}
