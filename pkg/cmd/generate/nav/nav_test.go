package nav

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleConfig = `{
  "item": "API",
  "groups": [
    {
      "group": "Things API",
      "pages": [
        "/doc/rest-api/things",
        "/doc/rest-api/things/list-things",
        "/doc/rest-api/things/get-thing"
      ]
    },
    {
      "group": "All APIs",
      "pages": [
        {
          "group": "Things",
          "root": "/doc/rest-api/things",
          "pages": []
        }
      ]
    },
    {
      "group": "Inline",
      "pages": ["/doc/rest-api/inline/one"]
    }
  ]
}
`

func TestRoundTripKeepsFormat(t *testing.T) {
	root, err := parseJSON([]byte(sampleConfig))
	if err != nil {
		t.Fatal(err)
	}

	got, err := marshalJSON(root)
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != sampleConfig {
		t.Errorf("round trip changed the file:\n%s", got)
	}
}

func TestPlace(t *testing.T) {
	root, err := parseJSON([]byte(sampleConfig))
	if err != nil {
		t.Fatal(err)
	}

	cfg := &config{path: "config/tab-api.json", root: root}

	placements, unplaced := place(
		[]*config{cfg},
		[]string{
			"/doc/rest-api/things/create-thing",
			"/doc/rest-api/inline/two",
			"/doc/rest-api/new-api/op",
		},
	)

	if len(placements) != 2 {
		t.Fatalf("placed %d pages, want 2: %v", len(placements), placements)
	}

	if placements[0].Group != "Things API" {
		t.Errorf("group = %q, want %q", placements[0].Group, "Things API")
	}

	if len(unplaced) != 1 || !strings.Contains(unplaced[0], "/doc/rest-api/new-api/op") {
		t.Errorf("unplaced = %v, want the new-api page", unplaced)
	}

	out, err := marshalJSON(cfg.root)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"\"/doc/rest-api/things/get-thing\",\n        \"/doc/rest-api/things/create-thing\"\n",
		"\"pages\": [\n        \"/doc/rest-api/inline/one\",\n        \"/doc/rest-api/inline/two\"\n      ]",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
}

func TestPlaceAmbiguous(t *testing.T) {
	root, err := parseJSON([]byte(`[
  {"group": "A", "pages": ["/doc/x/one"]},
  {"group": "B", "pages": ["/doc/x/two"]}
]`))
	if err != nil {
		t.Fatal(err)
	}

	placements, unplaced := place(
		[]*config{{path: "tab-a.json", root: root}},
		[]string{"/doc/x/three"},
	)

	if len(placements) != 0 || len(unplaced) != 1 || !strings.Contains(unplaced[0], "2 groups") {
		t.Errorf("placements = %v, unplaced = %v; want one ambiguity error", placements, unplaced)
	}
}

func TestFindPages(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"doc/rest-api/a/visible.mdx":  "---\ntitle: Visible\n---\nBody\n",
		"doc/rest-api/a/hidden.mdx":   "---\ntitle: Hidden\nhidden: true\n---\nBody\n",
		"doc/rest-api/a/redirect.mdx": "---\ntitle: Redirect\n---\nBody\n",
		"doc/rest-api/a/notes.txt":    "not a page",
		"doc/guides/outside.mdx":      "---\ntitle: Outside\n---\n",
	}

	for name, content := range files {
		full := filepath.Join(dir, name)

		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got, err := findPages(
		dir,
		[]string{"doc/rest-api"},
		map[string]struct{}{"/doc/rest-api/a/redirect": {}},
	)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 || got[0] != "/doc/rest-api/a/visible" {
		t.Errorf("findPages = %v, want only /doc/rest-api/a/visible", got)
	}
}

func TestIsHiddenIgnoresIndentedKeys(t *testing.T) {
	file := filepath.Join(t.TempDir(), "p.mdx")

	if err := os.WriteFile(
		file,
		[]byte("---\ntitle: T\nmeta:\n  hidden: true\n---\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	hidden, err := isHidden(file)
	if err != nil {
		t.Fatal(err)
	}

	if hidden {
		t.Error("an indented hidden key must not hide the page")
	}
}
