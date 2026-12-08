package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/nickbaf/datatui/internal/config"
	"github.com/nickbaf/datatui/internal/favorites"
	"github.com/nickbaf/datatui/internal/ui"
)

const favUsage = `datatui fav — manage favorites

  datatui fav list                       list saved favorites
  datatui fav rm NAME                    delete a favorite
  datatui fav add NAME [--force] -- ARGS save ARGS (what you would pass to
                                         datatui) as a favorite

  datatui fav add api -- k8s --context prod -n payments -l app=api -q 'level>=warn'
  datatui fav add web -- docker web db
  datatui fav add app -- -f /var/log/app.log
  datatui fav add tail-api -- cmd 'kubectl logs -f deploy/api -n prod'

Open one with datatui @NAME, or pick it on the start screen (datatui with
no arguments). --force replaces a favorite that already has the name.
`

// loadFavorites reads the saved favorites for the app. Favorites that were
// skipped (unknown kind…) are reported as a warning; a config file that
// cannot be read was already reported by applyRoles.
func loadFavorites(opts *ui.Options) []config.Favorite {
	path, err := config.Path()
	if err != nil {
		return nil
	}
	c, err := config.Load(path)
	if err != nil {
		return nil
	}
	opts.Favorites = c.Favorites
	if len(c.Warnings) > 0 {
		w := strings.Join(c.Warnings, "; ")
		if opts.Warning != "" {
			w = opts.Warning + "; " + w
		}
		opts.Warning = w
	}
	return c.Favorites
}

func findFavorite(favs []config.Favorite, name string) (config.Favorite, bool) {
	c := config.Config{Favorites: favs}
	return c.Favorite(name)
}

// runFav runs `datatui fav ...`.
func runFav(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stderr, favUsage)
		return nil
	}
	path, err := config.Path()
	if err != nil {
		return err
	}
	switch args[0] {
	case "list", "ls":
		if len(args) > 1 {
			return errors.New("fav list takes no arguments")
		}
		c, err := config.Load(path)
		if err != nil {
			return err
		}
		for _, w := range c.Warnings {
			fmt.Fprintln(stderr, "datatui: warning:", w)
		}
		if len(c.Favorites) == 0 {
			fmt.Fprintln(stdout, "No favorites yet. Save one in the app (ctrl+p → Save as favorite) or with")
			fmt.Fprintln(stdout, "  datatui fav add NAME -- ARGS")
			return nil
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		for _, f := range c.Favorites {
			fmt.Fprintf(tw, "@%s\t%s\n", f.Name, favorites.Describe(f))
		}
		return tw.Flush()
	case "rm", "remove", "delete":
		if len(args) != 2 {
			return errors.New("usage: datatui fav rm NAME")
		}
		name := args[1]
		var removed string
		_, err := config.Update(path, func(c *config.Config) error {
			f, ok := c.Favorite(name)
			if !ok {
				return fmt.Errorf("no favorite named %q (see datatui fav list)", config.SanitizeName(name))
			}
			removed = f.Name
			c.RemoveFavorite(name)
			return nil
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Deleted favorite %q\n", removed)
		return nil
	case "add", "save":
		rest := args[1:]
		force := false
		isForce := func(a string) bool { return a == "--force" || a == "-force" }
		for len(rest) > 0 && isForce(rest[0]) {
			force, rest = true, rest[1:]
		}
		if len(rest) == 0 {
			return errors.New("usage: datatui fav add NAME [--force] -- ARGS")
		}
		// The name comes first: a flag there ("-q", "--") is a mistake,
		// not a name.
		if strings.HasPrefix(rest[0], "-") {
			return fmt.Errorf("%q is not a favorite name; the name comes first: datatui fav add NAME [--force] -- ARGS", rest[0])
		}
		name := config.SanitizeName(rest[0])
		if name == "" {
			return errors.New("the favorite needs a name")
		}
		rest = rest[1:]
		for len(rest) > 0 && isForce(rest[0]) {
			force, rest = true, rest[1:]
		}
		if len(rest) > 0 && rest[0] == "--" {
			rest = rest[1:]
		}
		if len(rest) == 0 {
			return errors.New("fav add needs what to open after --, e.g. datatui fav add api -- k8s -n prod -l app=api")
		}
		if strings.HasPrefix(rest[0], "@") {
			return errors.New("a favorite cannot point at another favorite")
		}
		c, err := parseCLI(rest)
		if err != nil {
			return err
		}
		if c.help || c.version {
			return errors.New("fav add needs what to open, not -h or --version")
		}
		if c.fav != "" {
			return errors.New("a favorite cannot point at another favorite")
		}
		srcs, _, _, err := c.sources(false)
		if err != nil {
			return err
		}
		if len(srcs) == 0 {
			switch c.sub {
			case "k8s", "docker":
				// The picker would ask; a favorite without names means
				// every pod in the namespace, or every running container.
				_, _, p, _ := c.sources(false)
				if p != nil && p.K8s != nil {
					srcs = append(srcs, p.K8s)
				} else if p != nil && p.Docker != nil {
					srcs = append(srcs, p.Docker)
				}
			default:
				return errors.New("fav add needs files, k8s ..., docker ... or cmd ... after --")
			}
		}
		f, err := favorites.FromSources(srcs)
		if err != nil {
			return err
		}
		f.Name, f.Filter = name, c.q
		var replaced bool
		_, err = config.Update(path, func(cfg *config.Config) error {
			if old, ok := cfg.Favorite(name); ok && !force {
				return fmt.Errorf("a favorite named %q already exists (add --force to replace it)", old.Name)
			}
			r, perr := cfg.PutFavorite(f)
			replaced = r
			return perr
		})
		if err != nil {
			return err
		}
		verb := "Saved"
		if replaced {
			verb = "Replaced"
		}
		fmt.Fprintf(stdout, "%s favorite @%s: %s\n", verb, f.Name, favorites.Describe(f))
		return nil
	}
	return fmt.Errorf("unknown fav command %q (use list, add or rm)", args[0])
}
