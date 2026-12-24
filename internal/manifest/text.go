package manifest

import (
	"fmt"

	"go.farcloser.world/toml"

	"github.com/forkcloser/hermetic/internal/drawn"
)

// checkText refuses a manifest one of whose keys or strings holds a character
// that draws nothing: a control character, a line or paragraph separator, a
// character that changes how the ones around it are laid out. What a manifest
// says is shown as it is written to whoever approves it, one line a decision,
// and such a character would make up a line, or hide one.
//
// It reads the document as written and not as [Parse] holds it, so that a key
// added to the format is checked without being named here.
func checkText(content []byte) error {
	var written map[string]any

	if err := toml.Decode(content, &written); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, drawn.Error(err))
	}

	if err := drawn.Document(written); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	return nil
}
