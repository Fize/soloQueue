package qq

import "testing"

func TestNormalizeFaces(t *testing.T) {
	cases := []struct{ in, want string }{
		{`<faceType=1,faceId="178",ext="eyJ0ZXh0Ijoi5pac55y856yRIn0=">`, "😏"},
		{`哈哈<faceType=1,faceId="178",ext="eyJ0ZXh0Ijoi5pac55y856yRIn0=">好的`, "哈哈😏好的"},
		{`<faceType=1,faceId="14",ext="not-base64">`, "[表情#14]"},
		{`<faceType=1>`, "[表情]"},
		{`plain <b>text</b>`, "plain <b>text</b>"},
	}
	for _, c := range cases {
		if got := normalizeFaces(c.in); got != c.want {
			t.Errorf("normalizeFaces(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNormalizeFacesUnmappedName(t *testing.T) {
	// {"text":"未知表情"}
	in := `<faceType=1,faceId="999",ext="eyJ0ZXh0Ijoi5pyq55+l6KGo5oOFIn0=">`
	if got := normalizeFaces(in); got != "[未知表情]" {
		t.Errorf("got %q", got)
	}
}
