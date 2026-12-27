package walsy

import (
	_ "embed"
	"strings"
)

//go:embed release.tag
var releaseTag string

func ReleaseVersion() string {
	return strings.TrimSpace(releaseTag)
}
