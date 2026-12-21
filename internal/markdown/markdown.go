// Package markdown renders untrusted Markdown to HTML that is safe to embed in
// a page. It is the only code that turns Markdown into template.HTML.
package markdown

import (
	"bytes"
	"html/template"
	"net/url"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

// MaxSize is the length in bytes up to which text is parsed.
const MaxSize = 256 << 10

const linkRel = "noopener noreferrer nofollow"

var converter = goldmark.New(
	goldmark.WithParser(newParser()),
	goldmark.WithExtensions(
		// The alternative to the align attribute is an inline style, which the
		// Content-Security-Policy blocks.
		extension.NewTable(extension.WithTableCellAlignMethod(extension.TableCellAlignAttribute)),
		extension.Strikethrough,
	),
	goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(linkRenderer{}, 100))),
)

// newParser returns the CommonMark parser without raw HTML. Tags are then
// ordinary text, so they are shown escaped instead of being dropped, and a
// reader sees everything the author wrote, including HTML comments.
func newParser() parser.Parser {
	return parser.NewParser(
		parser.WithBlockParsers(
			util.Prioritized(parser.NewSetextHeadingParser(), 100),
			util.Prioritized(parser.NewThematicBreakParser(), 200),
			util.Prioritized(parser.NewListParser(), 300),
			util.Prioritized(parser.NewListItemParser(), 400),
			util.Prioritized(parser.NewCodeBlockParser(), 500),
			util.Prioritized(parser.NewATXHeadingParser(), 600),
			util.Prioritized(parser.NewFencedCodeBlockParser(), 700),
			util.Prioritized(parser.NewBlockquoteParser(), 800),
			util.Prioritized(parser.NewParagraphParser(), 1000),
		),
		parser.WithInlineParsers(
			util.Prioritized(parser.NewCodeSpanParser(), 100),
			util.Prioritized(parser.NewLinkParser(), 200),
			util.Prioritized(parser.NewAutoLinkParser(), 300),
			util.Prioritized(parser.NewEmphasisParser(), 500),
		),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
	)
}

// Render converts Markdown to HTML. Text longer than MaxSize is returned as
// escaped plain text in a <pre class="gm-text"> element.
func Render(text string) template.HTML {
	if len(text) > MaxSize {
		return plain(text)
	}
	var buf bytes.Buffer
	if err := converter.Convert([]byte(text), &buf); err != nil {
		return plain(text)
	}
	return template.HTML(buf.String())
}

func plain(text string) template.HTML {
	return template.HTML(`<pre class="gm-text">` + template.HTMLEscapeString(text) + `</pre>`)
}

// linkRenderer renders links with allowed targets only, and images as their
// alt text so that a document cannot trigger a request.
type linkRenderer struct{}

func (r linkRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindLink, r.link)
	reg.Register(ast.KindAutoLink, r.autoLink)
	reg.Register(ast.KindImage, r.image)
}

func (linkRenderer) link(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	// URLEscape also resolves entities, so the target is checked in exactly the
	// form in which it is written.
	target := util.URLEscape(n.(*ast.Link).Destination, true)
	if allowed(target) {
		if entering {
			openLink(w, target)
		} else {
			w.WriteString("</a>")
		}
	}
	return ast.WalkContinue, nil
}

func (linkRenderer) autoLink(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	link := n.(*ast.AutoLink)
	target, label := util.URLEscape(link.URL(source), false), util.EscapeHTML(link.Label(source))
	if link.AutoLinkType == ast.AutoLinkEmail {
		target = append([]byte("mailto:"), target...)
	}
	if !allowed(target) {
		w.Write(label)
		return ast.WalkContinue, nil
	}
	openLink(w, target)
	w.Write(label)
	w.WriteString("</a>")
	return ast.WalkContinue, nil
}

// image writes nothing itself: the children of an image are its alt text.
func (linkRenderer) image(util.BufWriter, []byte, ast.Node, bool) (ast.WalkStatus, error) {
	return ast.WalkContinue, nil
}

func openLink(w util.BufWriter, target []byte) {
	w.WriteString(`<a href="`)
	w.Write(util.EscapeHTML(target))
	w.WriteString(`" rel="` + linkRel + `">`)
}

// allowed reports whether target is an absolute http, https, or mailto URL.
// Relative targets would point at gm pages instead of repository files.
func allowed(target []byte) bool {
	u, err := url.Parse(string(target))
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return u.Opaque != ""
	}
	return false
}
