package lockfile

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/platform"
)

const header = "# Written by hermetic, from the manifest beside it. Do not edit: `hermetic lock` rewrites it.\n"

// Render is the lock as a file: tools by name, platforms in hermetic's order,
// names by name. The same lock always renders to the same bytes, and [Parse]
// reads them back to the same lock.
func (l Lock) Render() []byte {
	var out strings.Builder

	out.WriteString(header)
	fmt.Fprintf(&out, "schema = %d\n", Schema)

	for _, name := range slices.Sorted(maps.Keys(l.Tools)) {
		entry := l.Tools[name]
		table := "tools." + key(name)

		fmt.Fprintf(
			&out,
			"\n[%s]\nversion = %s\ndecision = %s\n",
			table,
			quote(entry.Version),
			quote(entry.Decision.String()),
		)

		out.WriteString(vouched(entry.Evidence, entry.Provenance))

		for _, target := range platform.All() {
			found, resolved := entry.Assets[target]
			if !resolved {
				continue
			}

			fmt.Fprintf(&out, "\n[%s.platforms.%s]\n", table, key(target.String()))
			fmt.Fprintf(&out, "url = %s\n", quote(found.URL))
			fmt.Fprintf(&out, "digest = %s\n", quote(found.Digest.String()))
			fmt.Fprintf(&out, "size = %d\n", found.Size)
			fmt.Fprintf(&out, "unpack = %s\n", quote(string(found.Unpack)))
			fmt.Fprintf(&out, "tree = %s\n", quote(found.Tree.String()))

			provides := make([]string, 0, len(found.Provides))
			for _, provided := range slices.Sorted(maps.Keys(found.Provides)) {
				provides = append(provides, key(provided)+" = "+quote(found.Provides[provided]))
			}

			fmt.Fprintf(&out, "provides = { %s }\n", strings.Join(provides, ", "))

			out.WriteString(outside(found.OutsideLinks))
		}
	}

	for _, name := range slices.Sorted(maps.Keys(l.Artifacts)) {
		entry := l.Artifacts[name]

		fmt.Fprintf(&out, "\n[artifacts.%s]\n", key(name))

		if entry.Version != "" {
			fmt.Fprintf(&out, "version = %s\n", quote(entry.Version))
		}

		fmt.Fprintf(&out, "decision = %s\n", quote(entry.Decision.String()))
		out.WriteString(vouched(entry.Evidence, entry.Provenance))
		fmt.Fprintf(&out, "url = %s\n", quote(entry.Asset.URL))
		fmt.Fprintf(&out, "digest = %s\n", quote(entry.Asset.Digest.String()))
		fmt.Fprintf(&out, "size = %d\n", entry.Asset.Size)
		fmt.Fprintf(&out, "unpack = %s\n", quote(string(entry.Asset.Unpack)))
		fmt.Fprintf(&out, "tree = %s\n", quote(entry.Asset.Tree.String()))
	}

	return []byte(out.String())
}

// vouched is the lines that say what was verified, when anything was.
func vouched(evidence []string, provenance bool) string {
	if len(evidence) == 0 {
		return ""
	}

	kinds := make([]string, len(evidence))
	for i, kind := range evidence {
		kinds[i] = quote(kind)
	}

	lines := fmt.Sprintf("evidence = [%s]\n", strings.Join(kinds, ", "))

	if provenance {
		lines += "provenance = true\n"
	}

	return lines
}

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// outside is the line of the links a tree holds though they point out of it, in
// order; none is no line.
func outside(links []string) string {
	if len(links) == 0 {
		return ""
	}

	quoted := make([]string, 0, len(links))
	for _, link := range slices.Sorted(slices.Values(links)) {
		quoted = append(quoted, quote(link))
	}

	return "outside-links = [" + strings.Join(quoted, ", ") + "]\n"
}

// key is a TOML key: bare where TOML allows it, quoted otherwise.
func key(name string) string {
	if bareKey.MatchString(name) {
		return name
	}

	return quote(name)
}

// quote is a TOML basic string.
func quote(value string) string {
	var out strings.Builder

	out.WriteByte('"')

	for _, char := range value {
		switch {
		case char == '"' || char == '\\':
			out.WriteByte('\\')
			out.WriteRune(char)
		case char < ' ' || char == 0x7f:
			fmt.Fprintf(&out, `\u%04X`, char)
		default:
			out.WriteRune(char)
		}
	}

	out.WriteByte('"')

	return out.String()
}
