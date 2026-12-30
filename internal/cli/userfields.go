package cli

import (
	"context"
	"errors"
	"flag"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/auth"
)

// userFields manages the fields of user accounts over the API (the same
// checks and audit as in the administration).
func (e *env) userFields(args []string) error {
	usage := errors.New("usage: ewiki user-fields list [--all] | add KEY --label-en TEXT [--label-de TEXT] [--type text|textarea|email|url|phone|date] [--visibility nobody|users|public] [--editable-by self|admins] [--required] [--sort N] | set KEY [the same flags] | archive KEY | restore KEY | purge KEY")
	if len(args) == 0 {
		return usage
	}
	sub, args := args[0], args[1:]
	var key string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		key, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("user-fields", flag.ContinueOnError)
	all := fs.Bool("all", false, "also the archived fields")
	labelEN := fs.String("label-en", "", "English label")
	labelDE := fs.String("label-de", "", "German label")
	typ := fs.String("type", "text", "type of the field")
	vis := fs.String("visibility", "users", "who sees the value: nobody (the person and admins), users, public")
	editable := fs.String("editable-by", "self", "who changes the value: self or admins")
	required := fs.Bool("required", false, "a value is required")
	sort := fs.Int("sort", 0, "position in the order")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if sub != "list" && key == "" {
		return usage
	}
	return e.withApp(false, func(ctx context.Context, a *app.App) error {
		c := cliAPI(ctx, a)
		path := "/api/v1/admin/user-fields/" + url.PathEscape(key)
		switch sub {
		case "list":
			var list []auth.UserField
			p := "/api/v1/user-fields"
			if *all {
				p = "/api/v1/admin/user-fields"
			}
			if err := c.do("GET", p, nil, &list); err != nil {
				return err
			}
			tw := tabwriter.NewWriter(e.stdout, 0, 4, 2, ' ', 0)
			rowln(tw, "KEY\tTYPE\tVISIBILITY\tEDITABLE BY\tREQUIRED\tARCHIVED\tLABEL")
			for _, f := range list {
				archived := "-"
				if f.ArchivedAt != nil {
					archived = f.ArchivedAt.Format("2006-01-02")
				}
				row(tw, "%s\t%s\t%s\t%s\t%t\t%s\t%s\n", f.Key, f.Type, f.Visibility, f.EditableBy, f.Required, archived, f.Labels["en"])
			}
			return tw.Flush()
		case "add":
			labels := map[string]string{"en": *labelEN}
			if *labelDE != "" {
				labels["de"] = *labelDE
			}
			in := auth.UserField{Key: key, Labels: labels, Type: *typ, Visibility: *vis, EditableBy: *editable, Required: *required, Sort: *sort}
			if err := c.do("POST", "/api/v1/admin/user-fields", in, nil); err != nil {
				return err
			}
			e.printf("added the user field %s ({{person.%s}})\n", key, key)
			return nil
		case "set":
			// the definition as it is, with the flags that were given
			var list []auth.UserField
			if err := c.do("GET", "/api/v1/admin/user-fields", nil, &list); err != nil {
				return err
			}
			i := slices.IndexFunc(list, func(f auth.UserField) bool { return f.Key == key })
			if i < 0 {
				return errors.New("no user field " + key)
			}
			f := list[i]
			fs.Visit(func(fl *flag.Flag) {
				switch fl.Name {
				case "label-en":
					f.Labels["en"] = *labelEN
				case "label-de":
					f.Labels["de"] = *labelDE
				case "type":
					f.Type = *typ
				case "visibility":
					f.Visibility = *vis
				case "editable-by":
					f.EditableBy = *editable
				case "required":
					f.Required = *required
				case "sort":
					f.Sort = *sort
				}
			})
			if err := c.do("PUT", path, f, nil); err != nil {
				return err
			}
			e.printf("changed the user field %s\n", key)
			return nil
		case "archive", "restore":
			if err := c.do("POST", path+"/"+sub, nil, nil); err != nil {
				return err
			}
			e.printf("%sd the user field %s\n", strings.TrimSuffix(sub, "e"), key)
			return nil
		case "purge":
			var res struct {
				Accounts int64 `json:"accounts"`
			}
			if err := c.do("DELETE", path, nil, &res); err != nil {
				return err
			}
			e.printf("deleted the user field %s and its values in %d accounts\n", key, res.Accounts)
			return nil
		}
		return usage
	})
}
