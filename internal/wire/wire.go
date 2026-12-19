// Package wire has the encoding/json/v2 options for JSON that scout
// exchanges with other programs: the clients of its protocol servers (CDP,
// WebDriver, the devtools frontend), browsers, pages, and files others
// wrote.
//
// Decode matches object member names to Go struct fields whatever their
// case (so that untagged fields take the protocols' camelCase names),
// accepts duplicate names (the last one wins) and strings that are not
// UTF-8. Encode orders map keys, for stable output, and writes strings that
// are not UTF-8 (a server's header in Latin-1) with replacement characters
// rather than failing a whole message for them.
package wire

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
)

var (
	Decode = json.JoinOptions(json.MatchCaseInsensitiveNames(true), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	Encode = json.JoinOptions(json.Deterministic(true), jsontext.AllowInvalidUTF8(true))
)
