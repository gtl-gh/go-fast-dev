package casbin

import "testing"

func TestKeyMatch2(t *testing.T) {
	cases := []struct {
		key1 string
		key2 string
		want bool
	}{
		{"/api/v1/user/42", "/api/v1/user/:id", true},
		{"/api/v1/user/42/profile", "/api/v1/user/:id", false},
		{"/api/v1/files/a/b/c", "/api/v1/files/*", true},
		{"/api/v1/exact", "/api/v1/exact", true},
		{"/api/v1/other", "/api/v1/exact", false},
	}
	for _, tc := range cases {
		got, err := KeyMatch2(tc.key1, tc.key2)
		if err != nil {
			t.Fatalf("KeyMatch2(%q, %q) error: %v", tc.key1, tc.key2, err)
		}
		if got != tc.want {
			t.Errorf("KeyMatch2(%q, %q) = %v, want %v", tc.key1, tc.key2, got, tc.want)
		}
	}
}
