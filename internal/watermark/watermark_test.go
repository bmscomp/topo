package watermark

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

const report = "{\n  \"iso\": true\n}\n"

func TestSignVerify(t *testing.T) {
	signed := Sign([]byte(report))
	if err := Verify(signed); err != nil {
		t.Fatalf("Verify(Sign(report)) = %v", err)
	}
	if got := string(bytes.TrimRight(signed, " \t\n")); got+"\n" != report {
		t.Errorf("Sign changed more than trailing whitespace: %q", signed)
	}
	var v map[string]bool // JSON readers skip the watermark
	if err := json.Unmarshal(signed, &v); err != nil || !v["iso"] {
		t.Errorf("signed JSON does not decode: %v %v", v, err)
	}
}

func TestVerifyRejects(t *testing.T) {
	signed := Sign([]byte(report))
	for name, tc := range map[string]struct {
		data []byte
		want error
	}{
		"unsigned":      {[]byte(report), ErrNoMark},
		"empty":         {nil, ErrNoMark},
		"edited":        {bytes.Replace(signed, []byte("true"), []byte("fals"), 1), ErrModified},
		"line appended": {append(bytes.Clone(signed), "x\n"...), ErrNoMark},
		"CRLF":          {bytes.ReplaceAll(signed, []byte("\n"), []byte("\r\n")), ErrNoMark},
	} {
		if err := Verify(tc.data); !errors.Is(err, tc.want) {
			t.Errorf("%s: Verify = %v, want %v", name, err, tc.want)
		}
	}
}

func TestKeyMatters(t *testing.T) {
	t.Setenv("KUBECTL_TOPO_KEY", "team-secret")
	signed := Sign([]byte(report))
	t.Setenv("KUBECTL_TOPO_KEY", "")
	if err := Verify(signed); !errors.Is(err, ErrModified) {
		t.Errorf("Verify with another key = %v, want ErrModified", err)
	}
}
