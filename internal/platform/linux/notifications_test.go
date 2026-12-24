//go:build linux && !android

package linux

import "testing"

// TestNotificationBodyIsText sends a body as text to a server that reads markup in it, and untouched to one that does not.
func TestNotificationBodyIsText(t *testing.T) {
	const body = `List<b>String</b> & "1 < 2" &amp; it's`
	for _, c := range []struct {
		caps map[string]bool
		want string
	}{
		{map[string]bool{"body": true, "body-markup": true}, `List&lt;b&gt;String&lt;/b&gt; &amp; "1 &lt; 2" &amp;amp; it's`},
		{map[string]bool{"body": true}, body},
		{nil, body},
	} {
		if got := noticeBody(body, c.caps); got != c.want {
			t.Errorf("a server of %v gets %q, want %q", c.caps, got, c.want)
		}
	}
}
