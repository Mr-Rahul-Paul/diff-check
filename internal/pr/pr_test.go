package pr

import "testing"

func TestParseGitHubRepo(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"https://github.com/acme/diffdeck.git", "acme/diffdeck", true},
		{"https://github.com/acme/diffdeck/", "acme/diffdeck", true},
		{"git@github.com:acme/diffdeck.git", "acme/diffdeck", true},
		{"ssh://git@github.com/acme/diffdeck.git", "acme/diffdeck", true},
		{"https://gitlab.com/acme/diffdeck.git", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := ParseGitHubRepo(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseGitHubRepo(%q) = (%q,%v), want (%q,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestOpenURLRejectsNonHTTPS(t *testing.T) {
	if err := OpenURL("file:///etc/passwd"); err == nil {
		t.Fatalf("expected error for non-HTTPS URL")
	}
	if err := OpenURL("http://example.com"); err == nil {
		t.Fatalf("expected error for plain HTTP URL")
	}
}
