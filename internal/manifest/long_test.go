package manifest_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/manifest"
)

// listed is count entries written as a list of TOML, each made by entry.
func listed(count int, entry func(int) string) string {
	var list strings.Builder

	list.WriteString("[")

	for index := range count {
		list.WriteString(strconv.Quote(entry(index)))
		list.WriteString(",")
	}

	list.WriteString("]")

	return list.String()
}

// counted makes the entries of a list: a prefix, then the entry's number.
func counted(prefix string) func(int) string {
	return func(index int) string { return prefix + strconv.Itoa(index) }
}

// provider is a tool's table: it provides the name given.
func provider(name, provided, more string) string {
	return "[tools." + name + "]\nsource = \"https://example.com/{version}/" + name + "\"\nversion = \"1.0.0\"\n" +
		"unpack = \"none\"\nprovides = { " + provided + " = \"" + name + "\" }\nopt-out.authenticity = \"none\"\n" + more
}

// A manifest is read before anyone allowed its project, at every name typed
// in its tree, and its lists are as long as its author made them; what the
// includes of a project pass and add comes on top, a file after the other,
// whatever bounds the length of one. Each list is read in a time that grows as
// it does: searched once for each of its entries, lists of these lengths take
// minutes.
func TestALongListIsNotSearchedOnceForEachOfItsEntries(t *testing.T) {
	t.Parallel()

	// Far more than any of these takes with the lists held as sets, under the
	// race detector on a loaded machine too, and less than each takes
	// searched: a bound that is passed is not one a slow machine made.
	const (
		most    = time.Minute
		entries = 400_000
		merged  = 200_000
		tools   = 20_000
	)

	header := "schema = 1\nplatforms = [\"linux/amd64\"]\n"
	including := header + "[[include]]\npath = \"base.toml\"\n"

	parsed := func(t *testing.T, text string) manifest.Manifest {
		t.Helper()

		read, err := manifest.Parse([]byte(text))
		if err != nil {
			t.Fatal(err)
		}

		return read
	}

	merge := func(t *testing.T, own, base string) {
		t.Helper()

		if _, err := parsed(t, own).Merge(
			[]manifest.Included{{Path: "base.toml", Manifest: parsed(t, base)}},
		); err != nil {
			t.Fatal(err)
		}
	}

	for title, read := range map[string]func(t *testing.T){
		"pass-env": func(t *testing.T) {
			t.Helper()
			parsed(t, header+"pass-env = "+listed(entries, counted("V"))+"\n")
		},
		"path": func(t *testing.T) {
			t.Helper()
			parsed(t, header+"path = "+listed(entries, counted("{project}/d"))+"\n")
		},
		"outside-links": func(t *testing.T) {
			t.Helper()
			parsed(t, header+provider("fmt", "fmt", "outside-links = "+listed(entries, counted("l"))+"\n"))
		},
		"includes": func(t *testing.T) {
			t.Helper()

			var text strings.Builder

			text.WriteString(header)

			for index := range entries {
				fmt.Fprintf(&text, "[[include]]\npath = \"shared/%d.toml\"\n", index)
			}

			parsed(t, text.String())
		},
		"what an include passes and adds to PATH": func(t *testing.T) {
			t.Helper()
			merge(t,
				header+"pass-env = "+listed(merged, counted("V"))+"\npath = "+
					listed(merged, counted("{project}/d"))+"\n[[include]]\npath = \"base.toml\"\n",
				header+"pass-env = "+listed(merged, counted("W"))+"\npath = "+
					listed(merged, counted("{project}/e"))+"\n")
		},
		// Each tool overrides the include for a name one of its tools provides,
		// under a name of its own. The tools are made from one that is read:
		// the decoder's own time grows faster than the tables it reads.
		"tools that override an include for a name they share": func(t *testing.T) {
			t.Helper()

			own := parsed(t, including+provider("mine", "shared", "overrides = \"base.toml\"\n"))
			base := parsed(t, header+provider("theirs", "shared", ""))
			mine, theirs := own.Tools["mine"], base.Tools["theirs"]

			delete(own.Tools, "mine")
			delete(base.Tools, "theirs")

			for index := range tools {
				provided := map[string]string{"p" + strconv.Itoa(index): "file"}

				mine.Provides, theirs.Provides = provided, provided
				own.Tools["o"+strconv.Itoa(index)], base.Tools["t"+strconv.Itoa(index)] = mine, theirs
			}

			if _, err := own.Merge([]manifest.Included{{Path: "base.toml", Manifest: base}}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			started := time.Now()

			read(t)

			if took := time.Since(started); took > most {
				t.Errorf("read in %s; want it in a time that grows as the list does, well under %s", took, most)
			}
		})
	}
}
