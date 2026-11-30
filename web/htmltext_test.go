package web

import (
	"strings"
	"testing"
)

func TestHTMLToTextExtractsReadableText(t *testing.T) {
	input := `<!doctype html>
<html><head><title>My &amp; Page</title>
<style>body { color: red }</style>
<script>alert("injected")</script>
</head>
<body>
  <h1>Hello</h1>
  <p>World &lt;3 &nbsp; friends &#8212; ok</p>
  <ul><li>one</li><li>two</li></ul>
  <pre>  code
    indented</pre>
  <div>line<br>break</div>
  <!-- hidden -->
</body></html>`

	doc := HTMLToText([]byte(input))
	if doc.Title != "My & Page" {
		t.Fatalf("title = %q", doc.Title)
	}
	for _, want := range []string{
		"Hello", "World <3 friends — ok", "- one", "- two",
		"  code", "    indented", "line", "break",
	} {
		if !strings.Contains(doc.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, doc.Text)
		}
	}
	for _, unwanted := range []string{"alert", "color: red", "hidden", "<h1>"} {
		if strings.Contains(doc.Text, unwanted) {
			t.Errorf("text still contains %q:\n%s", unwanted, doc.Text)
		}
	}
}

func TestHTMLToTextKeepsInlineSpacing(t *testing.T) {
	doc := HTMLToText([]byte(`<p><b>Hello</b> world <i>again</i></p>`))
	if doc.Text != "Hello world again" {
		t.Fatalf("text = %q", doc.Text)
	}
}

func TestHTMLToTextHandlesMalformedMarkup(t *testing.T) {
	doc := HTMLToText([]byte(`<p>a < b and no close<p>second`))
	if !strings.Contains(doc.Text, "a < b and no close") || !strings.Contains(doc.Text, "second") {
		t.Fatalf("text = %q", doc.Text)
	}
	// An unterminated comment must not panic or loop.
	if got := HTMLToText([]byte("<p>x<!-- never closed")); !strings.Contains(got.Text, "x") {
		t.Fatalf("text = %q", got.Text)
	}
}

func TestDecodeEntities(t *testing.T) {
	cases := map[string]string{
		"a &amp; b":        "a & b",
		"&#39;quoted&#39;": "'quoted'",
		"&#x2014;dash":     "—dash",
		"&unknown; stays":  "&unknown; stays",
		"a & b":            "a & b",
	}
	for input, want := range cases {
		if got := decodeEntities(input); got != want {
			t.Errorf("decodeEntities(%q) = %q, want %q", input, got, want)
		}
	}
}
