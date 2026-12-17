package pkgname

import "regexp"

var pattern = regexp.MustCompile(`^[A-Za-z0-9_+@][A-Za-z0-9_+@.-]*$`)

func Valid(name string) bool {
	return len(name) <= 255 && pattern.MatchString(name)
}
