package acctest

import (
	"regexp"
	"strings"
)

// regexpFor matches the text even where Terraform wraps the line.
func regexpFor(text string) *regexp.Regexp {
	words := strings.Fields(text)
	for i, w := range words {
		words[i] = regexp.QuoteMeta(w)
	}
	return regexp.MustCompile(strings.Join(words, `[\s│]+`))
}

// Error matches an error message.
func Error(text string) *regexp.Regexp { return regexpFor(text) }
