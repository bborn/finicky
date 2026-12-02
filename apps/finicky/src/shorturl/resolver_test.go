package shorturl

import "testing"

func TestExtractHostAndShortenerMatch(t *testing.T) {
	cases := []struct {
		url      string
		wantHost string
		isShort  bool
	}{
		{"https://bit.ly/3xyz", "bit.ly", true},
		{"https://T.CO/abc", "t.co", true},
		{"https://sub.aka.ms/path?x=1", "sub.aka.ms", true},
		{"https://notbit.ly/abc", "notbit.ly", false},
		{"https://github.com/bborn/influencekit", "github.com", false},
		{"https://user:pass@x.com:443/status/1#frag", "x.com", false},
		{"https://app.offerlab.com/login", "app.offerlab.com", false},
	}

	for _, tc := range cases {
		gotHost := extractHost(tc.url)
		if gotHost != tc.wantHost {
			t.Errorf("extractHost(%q) = %q, want %q", tc.url, gotHost, tc.wantHost)
		}
		if gotShort := isShortenerHost(gotHost); gotShort != tc.isShort {
			t.Errorf("isShortenerHost(%q) = %v, want %v", gotHost, gotShort, tc.isShort)
		}
	}
}
