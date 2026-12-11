package nav

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/MakeNowJust/heredoc"
	"github.com/algolia/docli/pkg/output"
	"github.com/algolia/docli/pkg/validate"
	"github.com/spf13/cobra"
)

// Options represents the options and flags for this command.
type Options struct {
	ConfigDir string
	DocDir    string
	Scopes    []string
	Check     bool
}

// Placement describes where a page goes in the navigation.
type Placement struct {
	Page  string
	File  string
	Group string
}

// NewCommand returns a new instance of the `generate nav` command.
func NewCommand() *cobra.Command {
	opts := &Options{}

	cmd := &cobra.Command{
		Use:   "nav",
		Short: "Add pages that are missing from the navigation",
		Long: heredoc.Doc(`
			This command finds MDX pages that none of the navigation config files list
			and adds each one to the group that holds its sibling pages.

			It only looks at the directories passed with --scope,
			which default to the generated API reference and SDK method pages.
			It skips pages with "hidden: true" in their frontmatter
			and pages that are redirect sources.

			New pages go at the end of their group.
			If no group, or more than one group, holds pages from the same directory,
			the command reports the page and exits with an error,
			because a person needs to decide where it goes.

			With --check, the command changes nothing.
			It lists the missing pages and exits with an error if there are any.
		`),
		Example: heredoc.Doc(`
			# Run from root of algolia/docs-new
			docli gen nav

			# Fail in CI if a page is missing from the navigation
			docli gen nav --check
		`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The arguments are valid at this point, so errors are about the docs,
			// not about how to use the command.
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true

			printer, err := output.New(cmd)
			if err != nil {
				return err
			}

			return runCommand(opts, printer)
		},
	}

	cmd.Flags().
		StringVar(&opts.ConfigDir, "config", "config", "Directory with the navigation config files")
	cmd.Flags().StringVar(&opts.DocDir, "root", ".", "Docs root that the page URLs are relative to")
	cmd.Flags().StringSliceVar(
		&opts.Scopes,
		"scope",
		[]string{"doc/rest-api", "doc/libraries/sdk/methods"},
		"Directories to check for pages missing from the navigation",
	)
	cmd.Flags().
		BoolVar(&opts.Check, "check", false, "Report missing pages and exit with an error without changing files")

	return cmd
}

func runCommand(opts *Options, printer *output.Printer) error {
	configs, missing, err := findMissing(opts)
	if err != nil {
		return err
	}

	if len(missing) == 0 {
		printer.Infof("Every page is in the navigation.\n")

		return nil
	}

	placements, unplaced := place(configs, missing)

	reportPlacements(printer, placements, opts.Check)

	if !opts.Check {
		if err = writeConfigs(configs, printer); err != nil {
			return err
		}
	}

	return summarize(printer, opts.Check, len(placements), unplaced)
}

// reportPlacements lists the pages the command adds, or in check mode, the pages that are missing.
func reportPlacements(printer *output.Printer, placements []Placement, check bool) {
	if len(placements) == 0 {
		return
	}

	header := "Added to the navigation:"
	if check {
		header = "Missing from the navigation:"
	}

	printer.Infof("%s\n", header)

	for _, p := range placements {
		printer.Infof("  %s (%s, %s)\n", p.Page, p.Group, filepath.Base(p.File))
	}
}

// summarize prints the pages that need a person and returns a one-line error.
func summarize(printer *output.Printer, check bool, placed int, unplaced []string) error {
	var problems []string

	if check && placed > 0 {
		problems = append(problems, fmt.Sprintf(
			"%d page(s) missing from the navigation. Run `docli gen nav` to add them", placed))
	}

	if len(unplaced) > 0 {
		printer.Errf("Can't place these pages:\n")

		for _, msg := range unplaced {
			printer.Errf("  %s\n", msg)
		}

		problems = append(problems, fmt.Sprintf(
			"%d page(s) need a group. Add them to the navigation by hand", len(unplaced)))
	}

	if len(problems) > 0 {
		return errors.New(strings.Join(problems, ". "))
	}

	return nil
}

// findMissing returns the loaded configs and the pages that none of them list.
func findMissing(opts *Options) ([]*config, []string, error) {
	if err := validate.ExistingDir(opts.ConfigDir, "config directory"); err != nil {
		return nil, nil, err
	}

	configs, err := loadConfigs(opts.ConfigDir)
	if err != nil {
		return nil, nil, err
	}

	skip, err := redirectSources(filepath.Join(opts.ConfigDir, "redirects.json"))
	if err != nil {
		return nil, nil, err
	}

	pages, err := findPages(opts.DocDir, opts.Scopes, skip)
	if err != nil {
		return nil, nil, err
	}

	listed := map[string]struct{}{}
	for _, cfg := range configs {
		collectListed(cfg.root, listed)
	}

	var missing []string

	for _, page := range pages {
		if _, ok := listed[page]; !ok {
			missing = append(missing, page)
		}
	}

	return configs, missing, nil
}

type config struct {
	path    string
	root    any
	changed bool
}

func loadConfigs(dir string) ([]*config, error) {
	files, err := filepath.Glob(filepath.Join(dir, "tab-*.json"))
	if err != nil {
		return nil, err
	}

	sort.Strings(files)

	configs := make([]*config, 0, len(files))

	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", file, err)
		}

		root, err := parseJSON(data)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}

		configs = append(configs, &config{path: file, root: root})
	}

	return configs, nil
}

func writeConfigs(configs []*config, printer *output.Printer) error {
	for _, cfg := range configs {
		if !cfg.changed {
			continue
		}

		data, err := marshalJSON(cfg.root)
		if err != nil {
			return fmt.Errorf("encode %s: %w", cfg.path, err)
		}

		err = printer.WriteFile(cfg.path, func(w io.Writer) error {
			_, err := w.Write(data)

			return err
		})
		if err != nil {
			return err
		}
	}

	return nil
}

// redirectSources returns the redirect source URLs. A missing file means none.
func redirectSources(file string) (map[string]struct{}, error) {
	sources := map[string]struct{}{}

	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return sources, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}

	root, err := parseJSON(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", file, err)
	}

	list, _ := root.(*array)
	if list == nil {
		return sources, nil
	}

	for _, item := range list.items {
		if obj, ok := item.(*object); ok {
			if src, ok := obj.get("source"); ok {
				if s, ok := src.(string); ok {
					sources[s] = struct{}{}
				}
			}
		}
	}

	return sources, nil
}

// findPages returns the sorted page URLs under the scopes,
// without hidden pages and redirect sources.
func findPages(root string, scopes []string, skip map[string]struct{}) ([]string, error) {
	var pages []string

	for _, scope := range scopes {
		dir := filepath.Join(root, scope)

		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if d.IsDir() || filepath.Ext(p) != ".mdx" {
				return nil
			}

			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}

			url := "/" + strings.TrimSuffix(filepath.ToSlash(rel), ".mdx")
			if _, ok := skip[url]; ok {
				return nil
			}

			hidden, err := isHidden(p)
			if err != nil {
				return err
			}

			if !hidden {
				pages = append(pages, url)
			}

			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("scan %s: %w", dir, err)
		}
	}

	sort.Strings(pages)

	return pages, nil
}

// isHidden reports whether the page frontmatter sets hidden: true.
func isHidden(file string) (bool, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", file, err)
	}

	rest, ok := bytes.CutPrefix(data, []byte("---\n"))
	if !ok {
		return false, nil
	}

	front, _, ok := bytes.Cut(rest, []byte("\n---"))
	if !ok {
		return false, nil
	}

	for _, line := range strings.Split(string(front), "\n") {
		if strings.TrimSpace(line) == "hidden: true" && !strings.HasPrefix(line, " ") {
			return true, nil
		}
	}

	return false, nil
}

// pageList returns the pages array of a navigation object, or nil.
func pageList(obj *object) *array {
	list, _ := obj.values["pages"].(*array)

	return list
}

// stringValue returns the string stored under key, or "".
func stringValue(obj *object, key string) string {
	s, _ := obj.values[key].(string)

	return s
}

// collectListed records every page and group root that the navigation lists.
func collectListed(node any, listed map[string]struct{}) {
	switch v := node.(type) {
	case *object:
		if root := stringValue(v, "root"); root != "" {
			listed[root] = struct{}{}
		}

		if list := pageList(v); list != nil {
			for _, item := range list.items {
				if s, ok := item.(string); ok {
					listed[s] = struct{}{}
				}
			}
		}

		for _, key := range v.keys {
			collectListed(v.values[key], listed)
		}
	case *array:
		for _, item := range v.items {
			collectListed(item, listed)
		}
	}
}

type groupRef struct {
	cfg   *config
	group *object
	name  string
}

// place adds each missing page to the one group that holds pages from the same directory.
// It returns the placements and a message for every page it couldn't place.
func place(configs []*config, missing []string) ([]Placement, []string) {
	var (
		placements []Placement
		unplaced   []string
	)

	for _, page := range missing {
		dir := path.Dir(page)

		var matches []groupRef

		for _, cfg := range configs {
			findGroups(cfg, cfg.root, dir, &matches)
		}

		switch len(matches) {
		case 0:
			unplaced = append(unplaced, fmt.Sprintf(
				"%s: no navigation group lists pages from %s. Add the page by hand", page, dir))
		case 1:
			insertPage(matches[0].group, page, dir)
			matches[0].cfg.changed = true
			placements = append(placements, Placement{
				Page: page, File: matches[0].cfg.path, Group: matches[0].name,
			})
		default:
			names := make([]string, 0, len(matches))
			for _, m := range matches {
				names = append(names, fmt.Sprintf("%q in %s", m.name, filepath.Base(m.cfg.path)))
			}

			unplaced = append(unplaced, fmt.Sprintf(
				"%s: %d groups list pages from %s (%s). Add the page by hand",
				page, len(matches), dir, strings.Join(names, ", ")))
		}
	}

	return placements, unplaced
}

// groupName returns the label of a group or tab item.
func groupName(obj *object) string {
	if name := stringValue(obj, "group"); name != "" {
		return name
	}

	return stringValue(obj, "item")
}

// findGroups collects the groups with a direct page child in dir.
func findGroups(cfg *config, node any, dir string, out *[]groupRef) {
	switch v := node.(type) {
	case *object:
		if list := pageList(v); list != nil && lastChildIndex(list.items, dir) >= 0 {
			*out = append(*out, groupRef{cfg: cfg, group: v, name: groupName(v)})
		}

		for _, key := range v.keys {
			findGroups(cfg, v.values[key], dir, out)
		}
	case *array:
		for _, item := range v.items {
			findGroups(cfg, item, dir, out)
		}
	}
}

// lastChildIndex returns the index of the last string page in dir, or -1.
func lastChildIndex(items []any, dir string) int {
	last := -1

	for i, item := range items {
		if s, ok := item.(string); ok && path.Dir(s) == dir {
			last = i
		}
	}

	return last
}

func insertPage(group *object, page, dir string) {
	list := pageList(group)
	at := lastChildIndex(list.items, dir) + 1

	list.items = append(list.items, nil)
	copy(list.items[at+1:], list.items[at:])
	list.items[at] = page
	list.inline = false
}
