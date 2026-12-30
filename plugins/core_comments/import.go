package core_comments

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
)

// importComment writes a comment of the full import (content.ImportComment)
// with the checks of a new comment and the rights of who imports: writing
// comments on the page, its blocks, the content policies (warnings
// accepted, a refusal only passed over as the import allows). Author and
// time come from the source. Nothing is announced: no notification, no
// event (decisions of the project owner of 21.12.2026).
func (p *Plugin) importComment(ctx context.Context, in content.ImportedComment) (int64, error) {
	host := p.host
	cat := in.CategoryID
	if !in.Test {
		var err error
		if cat, err = host.Content.ElementCategory(ctx, in.ElementID, acl.View); err != nil {
			return 0, err
		}
	}
	// in the test run the page does not exist yet: the rights of the
	// category it goes into
	if !in.Test && !p.canWrite(ctx, in.ElementID, cat) || in.Test && !host.CanElement(ctx, 0, cat, permWrite) {
		return 0, apperr.Forbidden("writing comments on this page is not allowed")
	}
	// what storing would change is refused unless the person accepted it
	if err := CheckImported(in.Body); errors.Is(err, content.ErrCommentChanged) && !in.AcceptChange {
		return 0, errors.Join(content.ErrImportChanged, err)
	}
	src := strings.TrimSpace(in.Body)
	if in.Quote != "" {
		// a comment on a piece of text: the text as a quote above it
		src = quoteMarkdown(in.Quote) + "\n\n" + src
	}
	if in.Resolved {
		src += "\n\n*" + host.T(ctx, host.Config.Get().I18n.DefaultLanguage, "core.comments.import_resolved", nil) + "*"
	}
	body, err := validBody(src)
	if err != nil {
		return 0, err
	}
	if err := p.guardBlocks(ctx, "", body); err != nil {
		return 0, err
	}
	if in.Test {
		return 0, nil
	}
	policy, err := p.checkPolicies(ctx, host, in.ElementID, cat, body, content.PolicyDecision{AcceptWarnings: true})
	if err != nil {
		return 0, err
	}
	parent := in.ParentID
	if parent != nil {
		// replies belong to the first comment of the thread
		var el int64
		var pp *int64
		// acl: checked above (writing on the page); the parent is a comment of this run
		if err := host.DB.QueryRow(ctx, `SELECT element_id, parent_id FROM plugin_comments WHERE id=$1`, *parent).Scan(&el, &pp); err != nil || el != in.ElementID {
			return 0, apperr.BadRequest("invalid parent comment")
		}
		if pp != nil {
			parent = pp
		}
	}
	author := strings.TrimSpace(in.AuthorName)
	if in.Author != nil {
		// the name of the account, as for every comment
		if err := host.DB.QueryRow(ctx, `SELECT display_name FROM users WHERE id=$1`, *in.Author).Scan(&author); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return 0, err
		}
	}
	if author == "" {
		author = "?"
	}
	// a name of the source without an account is kept as such, so that an
	// administrator can assign it to an account later (importnames.go)
	var imported *string
	if in.Author == nil && author != "?" {
		imported = &author
	}
	var id int64
	err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO plugin_comments(element_id, parent_id, author_id, author, body, status, created_at, updated_at, imported_author)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$7,$8) RETURNING id`, in.ElementID, parent, in.Author, author, body, statusPublished, in.At, imported).Scan(&id); err != nil {
			return err
		}
		if err := policy.Log(ctx, tx, "comment", id); err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, "comment.import", "comment", id, nil, map[string]any{"element_id": in.ElementID, "run": in.Run}); err != nil {
			return err
		}
		if in.InTx != nil {
			return in.InTx(ctx, tx, id)
		}
		return nil
	})
	return id, err
}

// relinkComment puts the addresses of the wiki in a comment of the full
// import (the second pass, after all lines; the import names only comments
// its run wrote, from import_refs). Its time stays that of the source, and
// nobody is told.
func (p *Plugin) relinkComment(ctx context.Context, run, id int64, rewrite func(string) string) (bool, error) {
	changed := false
	err := pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		var body string
		// acl: internal – a comment the run wrote (named by the import)
		err := tx.QueryRow(ctx, `SELECT body FROM plugin_comments WHERE id = $1 FOR UPDATE`, id).Scan(&body)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		next := rewrite(body)
		if next == body {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE plugin_comments SET body = $2 WHERE id = $1`, id, next); err != nil {
			return err
		}
		changed = true
		return audit.Log(ctx, tx, "comment.import_links", "comment", id, nil, map[string]any{"run": run})
	})
	return changed, err
}

// quoteMarkdown makes text a Markdown quote, line by line.
func quoteMarkdown(s string) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")), "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}
