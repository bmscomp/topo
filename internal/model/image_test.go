package model

import "testing"

func TestNormalizeImage(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"nginx", "docker.io/library/nginx:latest"},
		{"nginx:latest", "docker.io/library/nginx:latest"},
		{"docker.io/library/nginx:latest", "docker.io/library/nginx:latest"},
		{"nginx:1.27", "docker.io/library/nginx:1.27"},
		{"bitnami/redis:7", "docker.io/bitnami/redis:7"},
		{"ghcr.io/a/b:v1", "ghcr.io/a/b:v1"},
		{"localhost:5000/x", "localhost:5000/x:latest"},
		{"x@sha256:abc", "docker.io/library/x@sha256:abc"},
	} {
		if got := NormalizeImage(tc.in).String(); got != tc.want {
			t.Errorf("NormalizeImage(%q).String() = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestImageEqualIgnoreTag(t *testing.T) {
	a, b := NormalizeImage("nginx:1.26"), NormalizeImage("nginx:1.27")
	if a.Equal(b, false) {
		t.Error("nginx:1.26 equals nginx:1.27 without ignoreTag")
	}
	if !a.Equal(b, true) {
		t.Error("nginx:1.26 differs from nginx:1.27 with ignoreTag")
	}
}

func TestImageEqualDigest(t *testing.T) {
	a := NormalizeImage("nginx@sha256:abc")
	if !a.Equal(NormalizeImage("docker.io/library/nginx:1.27@sha256:abc"), false) {
		t.Error("same digest should be equal whatever the tag")
	}
	if a.Equal(NormalizeImage("nginx@sha256:def"), false) {
		t.Error("different digests should differ")
	}
}
