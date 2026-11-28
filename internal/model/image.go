package model

import "strings"

// Image is a container image reference in canonical form.
type Image struct {
	Registry, Repo, Tag, Digest string
}

// NormalizeImage parses s so that equivalent references (nginx, nginx:latest,
// docker.io/library/nginx:latest) yield the same Image.
func NormalizeImage(s string) Image {
	var img Image
	if at := strings.Index(s, "@"); at >= 0 {
		s, img.Digest = s[:at], s[at+1:]
	}
	if c := strings.LastIndex(s, ":"); c > strings.LastIndex(s, "/") {
		s, img.Tag = s[:c], s[c+1:]
	}
	img.Registry = "docker.io"
	if first, rest, ok := strings.Cut(s, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		img.Registry, s = first, rest
	}
	if img.Registry == "docker.io" && !strings.Contains(s, "/") {
		s = "library/" + s
	}
	img.Repo = s
	if img.Tag == "" && img.Digest == "" {
		img.Tag = "latest"
	}
	return img
}

// String returns registry/repo@digest when a digest is set, else registry/repo:tag.
func (i Image) String() string {
	if i.Digest != "" {
		return i.Registry + "/" + i.Repo + "@" + i.Digest
	}
	return i.Registry + "/" + i.Repo + ":" + i.Tag
}

// Equal compares registry and repo, then the digest if either side has one,
// else the tag; ignoreTag skips both tag and digest.
func (i Image) Equal(o Image, ignoreTag bool) bool {
	if i.Registry != o.Registry || i.Repo != o.Repo {
		return false
	}
	if ignoreTag {
		return true
	}
	if i.Digest != "" || o.Digest != "" {
		return i.Digest == o.Digest
	}
	return i.Tag == o.Tag
}
