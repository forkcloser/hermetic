package fetch_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/forkcloser/hermetic/internal/fetch"
)

// A page says where the next one is in a Link header, among links that are
// something else, in one header or in several.
func TestPageSaysWhereTheNextOneIs(t *testing.T) {
	t.Parallel()

	const next = "https://api.example/repositories/1/attestations/sha256:00?per_page=100&after=4,2"

	for title, test := range map[string]struct {
		links []string
		want  string
	}{
		"no link":                 {nil, ""},
		"the next page":           {[]string{`<` + next + `>; rel="next"`}, next},
		"after another link":      {[]string{`<https://docs.example/versions>; rel="deprecation"; type="text/html", <` + next + `>; rel="next"`}, next},
		"before another link":     {[]string{`<` + next + `>; rel="next", <https://docs.example/>; rel="deprecation"`}, next},
		"in a header of its own":  {[]string{`<https://docs.example/>; rel="deprecation"`, `<` + next + `>; rel="next"`}, next},
		"among relations":         {[]string{`<` + next + `>; rel="last next"`}, next},
		"a relation not quoted":   {[]string{`<` + next + `>;rel=next`}, next},
		"in capitals":             {[]string{`<` + next + `>; REL="Next"`}, next},
		"the first of two":        {[]string{`<` + next + `>; rel="next", <https://other.example/>; rel="next"`}, next},
		"another relation":        {[]string{`<` + next + `>; rel="prev"`}, ""},
		"a relation that has it":  {[]string{`<` + next + `>; rel="nextish"`}, ""},
		"a title that says next":  {[]string{`<https://docs.example/>; rel="help"; title="rel=next, <x>; rel=\"next\""`}, ""},
		"a title that says rel":   {[]string{`<https://docs.example/>; title="a; rel=next"; rel="help"`}, ""},
		"a comma in a title":      {[]string{`<https://docs.example/>; rel="help"; title="a, b", <` + next + `>; rel="next"`}, next},
		"the second rel":          {[]string{`<` + next + `>; rel="prev"; rel="next"`}, ""},
		"no target":               {[]string{`rel="next"`}, ""},
		"a target left open":      {[]string{`<` + next + `; rel="next"`}, ""},
		"words before the target": {[]string{`next <` + next + `>; rel="next"`}, ""},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			served := serve(t, func(writer http.ResponseWriter, request *http.Request) {
				for _, link := range test.links {
					writer.Header().Add("Link", link)
				}

				content(writer, request)
			}, nil)
			client := newFetch(t, fetch.Options{Roots: served.roots()})

			read, following, err := client.Page(t.Context(), served.URL+"/", 100)
			if err != nil || string(read) != "the content" || following != test.want {
				t.Errorf("Page = %q, %q, %v; want the content and %q", read, following, err, test.want)
			}
		})
	}
}

// A page is held to a length and fails as any read does.
func TestPageHoldsContentToALength(t *testing.T) {
	t.Parallel()

	served := serve(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Link", `<https://api.example/2>; rel="next"`)

		if request.URL.Path == "/absent" {
			http.NotFound(writer, request)

			return
		}

		content(writer, request)
	}, nil)
	client := newFetch(t, fetch.Options{Roots: served.roots()})

	if _, following, err := client.Page(
		t.Context(),
		served.URL+"/",
		3,
	); !errors.Is(err, fetch.ErrTooLong) ||
		following != "" {
		t.Errorf("Page = %q, %v; want content too long and no next page", following, err)
	}

	if _, following, err := client.Page(
		t.Context(),
		served.URL+"/absent",
		100,
	); !errors.Is(err, fetch.ErrStatus) ||
		following != "" {
		t.Errorf("Page = %q, %v; want a status and no next page", following, err)
	}
}
