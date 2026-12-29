package protection

import "testing"

func FuzzBuildCanonicalString(f *testing.F) {
	f.Add("GET", "/a/../../b", "z=1&a=2&a=1", "body", "app1", "1700000000000", "nonce1")
	f.Fuzz(func(t *testing.T, method, rawPath, query, body, appID, ts, nonce string) {
		out := BuildCanonicalString(SignatureInput{
			Method:   method,
			RawPath:  rawPath,
			RawQuery: query,
			RawBody:  []byte(body),
			AppID:    appID,
			TSMillis: ts,
			Nonce:    nonce,
		})
		if out == "" {
			t.Fatalf("canonical string must never be empty")
		}
	})
}
