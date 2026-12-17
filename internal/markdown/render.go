package markdown

import (
	"bytes"

	"github.com/yuin/goldmark/v2/extension"
	"github.com/yuin/goldmark/v2/parser"
	gmhtml "github.com/yuin/goldmark/v2/renderer/html"
	"github.com/yuin/goldmark/v2/util"
)

// Markdown of pages: GitHub Flavored Markdown with macro directives. Raw
// HTML is allowed (GFM) because the result is always sanitized afterwards.
var (
	mdParser = parser.New(
		parser.WithExtensions(extension.NewGFMParser(), ParserExtension{}),
		parser.WithAutoHeadingID(),
	)
	mdRenderer = gmhtml.New(
		gmhtml.WithExtensions(extension.NewGFMHTMLRenderer(), RendererExtension{}),
		gmhtml.WithUnsafe(),
	)
)

// Markdown of comments: the same GFM with sizes of images, but without
// macro directives (comments hold no blocks) and with a hard line break for every new line, as people
// expect it when they type into a box (as in the comments of GitHub).
var (
	commentParser = parser.New(
		parser.WithExtensions(extension.NewGFMParser(), commentExtension{}),
	)
	commentRenderer = gmhtml.New(
		gmhtml.WithExtensions(extension.NewGFMHTMLRenderer(), RendererExtension{}),
		gmhtml.WithUnsafe(),
		gmhtml.WithHardWraps(),
	)
)

// commentExtension takes the attributes of pages, but no directives.
type commentExtension struct{}

// ParserOptions implements parser.Extension.
func (commentExtension) ParserOptions(*parser.Config) []parser.Option {
	return []parser.Option{
		parser.WithASTTransformers(util.Prioritized[parser.ASTTransformer](attributeTransformer{}, 100)),
	}
}

// CommentToHTML renders the Markdown of a comment to (unsanitized) HTML.
func CommentToHTML(src string) (string, error) {
	var buf bytes.Buffer
	b := []byte(src)
	if err := commentRenderer.Render(&buf, b, commentParser.Parse(b)); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// ToHTML renders Markdown to (unsanitized) HTML.
func ToHTML(src string) (string, error) {
	var buf bytes.Buffer
	b := []byte(src)
	if err := mdRenderer.Render(&buf, b, mdParser.Parse(b)); err != nil {
		return "", err
	}
	return buf.String(), nil
}
