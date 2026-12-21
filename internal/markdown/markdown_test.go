package markdown

import (
	"regexp"
	"strings"
	"testing"
)

type example struct{ in, want string }

func render(text string) string { return strings.TrimSpace(string(Render(text))) }

func wantRendered(t *testing.T, examples []example) {
	t.Helper()
	for _, e := range examples {
		if got := render(e.in); got != e.want {
			t.Errorf("Render(%q) = %q, want %q", e.in, got, e.want)
		}
	}
}

func TestRender(t *testing.T) {
	wantRendered(t, []example{
		{"", ""},
		{"# Title", "<h1>Title</h1>"},
		{"**bold** and ~~gone~~", "<p><strong>bold</strong> and <del>gone</del></p>"},
		{"`a < b`", "<p><code>a &lt; b</code></p>"},
		{"- one\n- two", "<ul>\n<li>one</li>\n<li>two</li>\n</ul>"},
		{"```\n**raw** <b>\n```", "<pre><code>**raw** &lt;b&gt;\n</code></pre>"},
		{"# Title {#actions .x}", "<h1>Title {#actions .x}</h1>"},
		{"www.example.com", "<p>www.example.com</p>"},
	})
}

func TestRawHTMLIsShownAsText(t *testing.T) {
	tag := regexp.MustCompile(`(?i)<(script|b|div|img|!--)`)
	for _, e := range []example{
		{"<script>alert(1)</script>", "&lt;script&gt;alert(1)&lt;/script&gt;"},
		{"<SCRIPT\nsrc=x></SCRIPT>", "&lt;SCRIPT\nsrc=x&gt;"},
		{"text <b>bold</b>", "text &lt;b&gt;bold&lt;/b&gt;"},
		{"<div style=\"color:red\">\n\nx\n</div>", "&lt;div style=&quot;color:red&quot;&gt;"},
		{"<img src=x onerror=alert(1)>", "&lt;img src=x onerror=alert(1)&gt;"},
		{"<!-- hidden note -->", "&lt;!-- hidden note --&gt;"},
	} {
		got := render(e.in)
		if !strings.Contains(got, e.want) || tag.MatchString(got) {
			t.Errorf("Render(%q) = %q, want it to contain %q and no raw HTML", e.in, got, e.want)
		}
	}
}

func TestAllowedLinks(t *testing.T) {
	link := func(target, text string) string {
		return `<p><a href="` + target + `" rel="noopener noreferrer nofollow">` + text + `</a></p>`
	}
	wantRendered(t, []example{
		{"[x](https://example.com/a?b=1&c=2)", link("https://example.com/a?b=1&amp;c=2", "x")},
		{"[x](http://example.com \"title\")", link("http://example.com", "x")},
		{"[x](HTTPS://example.com)", link("HTTPS://example.com", "x")},
		{"[x](https&colon;//example.com)", link("https://example.com", "x")},
		{"[x](mailto:a@example.com)", link("mailto:a@example.com", "x")},
		{"[*x*][r]\n\n[r]: https://example.com", link("https://example.com", "<em>x</em>")},
		{"<https://example.com>", link("https://example.com", "https://example.com")},
		{"<a@example.com>", link("mailto:a@example.com", "a@example.com")},
		{"[x](<https://example.com/\" onclick=\"y>)", link("https://example.com/%22%20onclick=%22y", "x")},
	})
}

func TestOtherLinksShowTheirText(t *testing.T) {
	for _, target := range []string{
		"javascript:alert(1)",
		"JaVaScRiPt:alert(1)",
		"javascript&colon;alert(1)",
		"&#106;avascript:alert(1)",
		"&#x6A;avascript:alert(1)",
		"java&Tab;script:alert(1)",
		"vbscript:x",
		"data:text/html,x",
		"DATA:text/html;base64,eA==",
		"file:///etc/passwd",
		"ftp://example.com",
		"docs/guide.md",
		"/projects/demo",
		"../x",
		"#actions",
		"?state=closed",
		"//example.com",
		"https:example.com",
		"https:///example.com",
		"mailto:",
		"",
	} {
		for _, in := range []string{"[text](" + target + ")", "[text][r]\n\n[r]: <" + target + ">"} {
			if got := render(in); strings.Contains(got, "<a") || !strings.Contains(got, "text") {
				t.Errorf("Render(%q) = %q, want the text without a link", in, got)
			}
		}
	}
	wantRendered(t, []example{
		{"<javascript:alert(1)>", "<p>javascript:alert(1)</p>"},
		{"<JAVASCRIPT:alert(1)>", "<p>JAVASCRIPT:alert(1)</p>"},
		{"<data:text/html,x>", "<p>data:text/html,x</p>"},
		{"<ftp://example.com>", "<p>ftp://example.com</p>"},
	})
}

func TestImagesBecomeAltText(t *testing.T) {
	wantRendered(t, []example{
		{"![a chart](https://example.com/x.png)", "<p>a chart</p>"},
		{"![a <b> chart](x.png \"title\")", "<p>a &lt;b&gt; chart</p>"},
		{"![](https://example.com/x.png)", "<p></p>"},
		{"![x](javascript:alert(1))", "<p>x</p>"},
		{"![logo][r]\n\n[r]: https://example.com/x.png", "<p>logo</p>"},
		{"[![badge](https://example.com/b.png)](javascript:alert(1))", "<p>badge</p>"},
	})
}

func TestTableAlignmentHasNoInlineStyle(t *testing.T) {
	got := render("| l | c | r |\n|:--|:-:|--:|\n| 1 | 2 | 3 |")
	for _, want := range []string{
		`<th align="left">l</th>`, `<th align="center">c</th>`, `<td align="center">2</td>`, `<td align="right">3</td>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "style") {
		t.Errorf("inline style in\n%s", got)
	}
}

func TestSizeLimit(t *testing.T) {
	const start = "**a** <script>\n"
	atLimit := start + strings.Repeat("x", MaxSize-len(start))
	if got := render(atLimit); !strings.HasPrefix(got, "<p><strong>a</strong> &lt;script&gt;") {
		t.Errorf("text of the maximum size is not rendered: %.80q", got)
	}
	got := render(atLimit + "x")
	if !strings.HasPrefix(got, `<pre class="gm-text">**a** &lt;script&gt;`) || !strings.HasSuffix(got, "x</pre>") {
		t.Errorf("text over the maximum size is not escaped plain text: %.80q", got)
	}
}
