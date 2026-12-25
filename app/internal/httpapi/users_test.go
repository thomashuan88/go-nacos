package httpapi

import (
	"strings"
	"testing"

	"user-api/internal/store"
)

func TestNormalizeUserInput(t *testing.T) {
	tests := []struct {
		name    string
		in      store.UserInput
		want    store.UserInput
		wantErr string
	}{
		{
			name: "valid with defaults",
			in:   store.UserInput{Username: "  Alice ", Email: " Alice@Example.com ", FullName: " Alice Tan "},
			want: store.UserInput{Username: "alice", Email: "alice@example.com", FullName: "Alice Tan", Role: "user"},
		},
		{
			name: "valid admin",
			in:   store.UserInput{Username: "root.user", Email: "root@example.com", FullName: "Root", Role: "ADMIN"},
			want: store.UserInput{Username: "root.user", Email: "root@example.com", FullName: "Root", Role: "admin"},
		},
		{
			name:    "username too short",
			in:      store.UserInput{Username: "ab", Email: "ab@example.com", FullName: "Ab"},
			wantErr: "username must be",
		},
		{
			name:    "username invalid chars",
			in:      store.UserInput{Username: "bad name!", Email: "bad@example.com", FullName: "Bad"},
			wantErr: "username must be",
		},
		{
			name:    "invalid email",
			in:      store.UserInput{Username: "alice", Email: "not-an-email", FullName: "Alice"},
			wantErr: "email must be",
		},
		{
			name:    "display name email rejected",
			in:      store.UserInput{Username: "alice", Email: "Alice <alice@example.com>", FullName: "Alice"},
			wantErr: "email must be",
		},
		{
			name:    "missing full name",
			in:      store.UserInput{Username: "alice", Email: "alice@example.com", FullName: "   "},
			wantErr: "full_name",
		},
		{
			name:    "invalid role",
			in:      store.UserInput{Username: "alice", Email: "alice@example.com", FullName: "Alice", Role: "superuser"},
			wantErr: "role must be",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeUserInput(tc.in)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("normalizeUserInput() error = nil, want error containing %q", tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("normalizeUserInput() error = %q, want containing %q", err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeUserInput() unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("normalizeUserInput() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
