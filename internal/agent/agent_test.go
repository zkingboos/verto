package agent

import "testing"

func TestResolveFullImage(t *testing.T) {
	cases := []struct {
		name  string
		image string
		sha   string
		want  string
	}{
		{
			name:  "empty image",
			image: "",
			sha:   "abc1234",
			want:  "",
		},
		{
			name:  "untagged image appends sha",
			image: "registry.acme.example.com/acme/api",
			sha:   "abc1234",
			want:  "registry.acme.example.com/acme/api:abc1234",
		},
		{
			name:  "registry with port and untagged image appends sha",
			image: "registry.acme.example.com:5000/acme/api",
			sha:   "abc1234",
			want:  "registry.acme.example.com:5000/acme/api:abc1234",
		},
		{
			name:  "already tagged image is not double-tagged",
			image: "registry.acme.example.com/acme/api:v1.2.3",
			sha:   "abc1234",
			want:  "registry.acme.example.com/acme/api:v1.2.3",
		},
		{
			name:  "registry with port and already tagged image is not double-tagged",
			image: "registry.acme.example.com:5000/acme/api:staging-abc1234",
			sha:   "abc1234567890",
			want:  "registry.acme.example.com:5000/acme/api:staging-abc1234",
		},
		{
			name:  "digest-pinned image is not double-tagged",
			image: "registry.acme.example.com/acme/api@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			sha:   "abc1234",
			want:  "registry.acme.example.com/acme/api@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		},
		{
			name:  "tagged and digest-pinned image is preserved",
			image: "registry.acme.example.com:5000/acme/api:v1@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			sha:   "abc1234",
			want:  "registry.acme.example.com:5000/acme/api:v1@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveFullImage(tc.image, tc.sha); got != tc.want {
				t.Errorf("resolveFullImage(%q, %q) = %q, want %q", tc.image, tc.sha, got, tc.want)
			}
		})
	}
}
