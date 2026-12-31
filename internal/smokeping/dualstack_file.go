package smokeping

import (
	"fmt"
	"regexp"
	"strings"
)

var dualStackFileComponent = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// ValidateDualStackFilePath limits the optional comparison file to a bounded
// relative path. The app opens its components without following symlinks.
func ValidateDualStackFilePath(path string) error {
	if path == "" || len(path) > 4096 {
		return fmt.Errorf("require a relative file path of 1 to 4096 bytes")
	}
	components := strings.Split(path, "/")
	if len(components) > 32 {
		return fmt.Errorf("file path exceeds 32 components")
	}
	for _, component := range components {
		if component == "." || component == ".." || !dualStackFileComponent.MatchString(component) {
			return fmt.Errorf("require clean relative path components containing only letters, digits, dot, underscore or hyphen")
		}
	}
	return nil
}
