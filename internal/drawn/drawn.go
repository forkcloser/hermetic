// Package drawn writes text hermetic did not write itself so that a terminal
// draws all of it, on the line it is written on.
package drawn

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Is reports whether a terminal draws a character where it stands: a letter, a
// mark, a digit, a sign, a space. A control character, a line break among
// them, a separator of lines or of paragraphs and a character of format are
// not.
func Is(char rune) bool {
	return unicode.IsGraphic(char)
}

// Line is text with every character that is not drawn written as Go writes it
// in a string (a line break as \n, an escape as \x1b), and every byte that is
// no UTF-8 as the character that stands for one. What it returns is one line,
// and moves nothing on a terminal.
func Line(text string) string {
	if utf8.ValidString(text) && !strings.ContainsFunc(text, func(char rune) bool { return !Is(char) }) {
		return text
	}

	var line strings.Builder

	for _, char := range text {
		if Is(char) {
			line.WriteRune(char)

			continue
		}

		quoted := strconv.QuoteRuneToASCII(char)
		line.WriteString(quoted[1 : len(quoted)-1])
	}

	return line.String()
}

// Sprintf is a text in a format of hermetic's own, with each value it holds
// written as fmt writes it under its verb, and then as [Line] writes that. A
// line break or a tab of the format stands; one of a value held does not, so
// that nothing held ends the line it is on or the column it is in.
func Sprintf(format string, held ...any) string {
	written := make([]any, len(held))

	for index, each := range held {
		written[index] = text{each}
	}

	return fmt.Sprintf(format, written...)
}

// text is a value held by a format of [Sprintf].
type text struct{ held any }

// Format writes the value as its verb and its flags have fmt write it, with
// what is not drawn written as an escape.
func (t text) Format(state fmt.State, verb rune) {
	// Nothing to do with a failure to write: fmt reports none either.
	_, _ = io.WriteString(state, Line(fmt.Sprintf(fmt.FormatString(state, verb), t.held)))
}

// Error is an error whose rows are the ones hermetic wrote, each as [Line]
// writes it. It wraps the error it is given.
//
// A line break ends a row where the error, or one it wraps, is several errors
// joined, each a row or more: [errors.Join], [Rows]. Any other line break is
// text hermetic was given, and is written as \n.
func Error(err error) error {
	if err == nil {
		return nil
	}

	return said{err}
}

// Rows is an error of several rows, the first what head says and each of the
// others a row of its own, which [Error] writes as such.
func Rows(head error, rows ...string) error {
	joined := make([]error, 0, len(rows)+1)
	joined = append(joined, head)

	for _, each := range rows {
		joined = append(joined, row(each))
	}

	return errors.Join(joined...)
}

type row string

func (r row) Error() string { return string(r) }

type said struct{ err error }

func (s said) Error() string {
	text := s.err.Error()

	var (
		rows  []string
		start int
	)

	for _, end := range breaks(s.err, text, 0) {
		rows = append(rows, Line(text[start:end]))
		start = end + 1
	}

	return strings.Join(append(rows, Line(text[start:])), "\n")
}

func (s said) Unwrap() error { return s.err }

// breaks is where in an error's text, which starts at offset from, a line
// break ends a row: between two of the errors a join holds, wherever in the
// error the join is wrapped. They are in the order of the text.
func breaks(err error, text string, from int) []int {
	var wrapped []error

	switch read := err.(type) { //nolint:errorlint // The tree is walked a node at a time, as errors.Is walks it.
	case interface{ Unwrap() []error }:
		wrapped = read.Unwrap()

		if joined(wrapped, text) {
			return between(wrapped, from)
		}
	case interface{ Unwrap() error }:
		wrapped = []error{read.Unwrap()}
	}

	var found []int

	// A wrapped error is said after what its wrapper says of it, so the last
	// place its text stands is its own.
	for _, each := range wrapped {
		if each == nil {
			continue
		}

		said := each.Error()
		if at := strings.LastIndex(text, said); at >= 0 && said != "" {
			found = append(found, breaks(each, said, from+at)...)
		}
	}

	slices.Sort(found)

	return slices.Compact(found)
}

// between is the breaks of a join whose text starts at offset from: the one
// after each of its errors but the last, and the ones in each.
func between(wrapped []error, from int) []int {
	var found []int

	for at, each := range wrapped {
		if at > 0 {
			found = append(found, from)
			from++
		}

		said := each.Error()
		found = append(found, breaks(each, said, from)...)
		from += len(said)
	}

	return found
}

// joined reports whether a text is the texts of errors, one a row or more.
func joined(wrapped []error, text string) bool {
	if len(wrapped) < 2 {
		return false
	}

	texts := make([]string, 0, len(wrapped))

	for _, each := range wrapped {
		if each == nil {
			return false
		}

		texts = append(texts, each.Error())
	}

	return strings.Join(texts, "\n") == text
}

// Document refuses a document one of whose keys or strings holds a character
// that is not drawn, saying where. value is the document as a decoder reads it
// into values of no type of its own, a table as a map[string]any and a list as
// a []any, so that a key is checked whether or not who reads the document
// knows it.
func Document(value any) error {
	return all("", value)
}

// all checks every key and every string under a value of the document, which
// is at where.
func all(where string, value any) error {
	switch read := value.(type) {
	case string:
		return drawnText(where, "", read)
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(read)) {
			if err := drawnText(where, "the key ", key); err != nil {
				return err
			}

			if err := all(under(where, key), read[key]); err != nil {
				return err
			}
		}
	case []any:
		for at, each := range read {
			if err := all(where+"["+strconv.Itoa(at)+"]", each); err != nil {
				return err
			}
		}
	}

	return nil
}

// under is the place of a key in the table at where.
func under(where, key string) string {
	if where == "" {
		return key
	}

	return where + "." + key
}

func drawnText(where, what, held string) error {
	for _, char := range held {
		if Is(char) {
			continue
		}

		// Quoted, so that the message does not carry the character it refuses.
		said := fmt.Sprintf("%s%+q holds %U, a character that draws nothing", what, held, char)
		if where != "" {
			said = strconv.Quote(where) + ": " + said
		}

		return undrawn(said)
	}

	return nil
}

type undrawn string

func (u undrawn) Error() string { return string(u) }
