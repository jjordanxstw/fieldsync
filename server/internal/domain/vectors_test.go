package domain

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// vectorFile is shared with the TypeScript implementation in mobile/.
var vectorFile = filepath.Join("..", "..", "..", "testdata", "mutation-vectors.json")

type mutationVectors struct {
	Valid []struct {
		Name     string          `json:"name"`
		Mutation json.RawMessage `json:"mutation"`
	} `json:"valid"`
	Invalid []struct {
		Name     string          `json:"name"`
		Mutation json.RawMessage `json:"mutation"`
		Error    struct {
			Code  Code   `json:"code"`
			Field string `json:"field"`
		} `json:"error"`
	} `json:"invalid"`
}

func loadVectors(t testing.TB) mutationVectors {
	t.Helper()
	data, err := os.ReadFile(vectorFile)
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	var v mutationVectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("decode vectors: %v", err)
	}
	return v
}

func TestVectorValidMutations(t *testing.T) {
	for _, tc := range loadVectors(t).Valid {
		t.Run(tc.Name, func(t *testing.T) {
			m, err := ParseMutation(tc.Mutation)
			if err != nil {
				t.Fatalf("ParseMutation() error = %v", err)
			}
			var raw struct {
				ID     string         `json:"id"`
				Fields map[string]any `json:"fields"`
			}
			if err := json.Unmarshal(tc.Mutation, &raw); err != nil {
				t.Fatal(err)
			}
			if m.ID != raw.ID {
				t.Errorf("ID = %q, want %q", m.ID, raw.ID)
			}
			if len(m.Fields) != len(raw.Fields) {
				t.Errorf("parsed %d fields, want %d", len(m.Fields), len(raw.Fields))
			}
			if id, ok := MutationID(tc.Mutation); !ok || id != raw.ID {
				t.Errorf("MutationID() = %q, %v; want %q, true", id, ok, raw.ID)
			}
		})
	}
}

func TestVectorInvalidMutations(t *testing.T) {
	for _, tc := range loadVectors(t).Invalid {
		t.Run(tc.Name, func(t *testing.T) {
			_, err := ParseMutation(tc.Mutation)
			var verr *ValidationError
			if !errors.As(err, &verr) {
				t.Fatalf("ParseMutation() error = %v, want a *ValidationError", err)
			}
			if verr.Code != tc.Error.Code || verr.Field != tc.Error.Field {
				t.Errorf("error = %s/%q (%s), want %s/%q", verr.Code, verr.Field, verr.Message, tc.Error.Code, tc.Error.Field)
			}
			if verr.Message == "" {
				t.Error("error has no message")
			}
		})
	}
}
