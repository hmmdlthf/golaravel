package customdomain

import "strings"

// Serves says which part of an app a domain opens. A customer with several
// domains can have the website on one and the admin panel on another.
type Serves string

const (
	// ServesAll opens everything. The zero value means the same.
	ServesAll Serves = "ALL"
	// ServesSite opens what visitors see, and not the admin panel.
	ServesSite Serves = "SITE"
	// ServesAdmin opens the admin panel, and not the website.
	ServesAdmin Serves = "ADMIN"
)

// ParseServes reads a stored or submitted value; "" is ServesAll.
func ParseServes(v string) (Serves, error) {
	switch s := Serves(strings.ToUpper(strings.TrimSpace(v))); s {
	case "":
		return ServesAll, nil
	case ServesAll, ServesSite, ServesAdmin:
		return s, nil
	}
	return "", Invalid("Choose what this domain opens.")
}

// Site reports whether the website opens on the domain.
func (s Serves) Site() bool { return s != ServesAdmin }

// Admin reports whether the admin panel opens on the domain.
func (s Serves) Admin() bool { return s != ServesSite }

// Opens reports whether the domain opens a part of the app (Areas.Of).
func (s Serves) Opens(area Serves) bool {
	switch area {
	case ServesSite:
		return s.Site()
	case ServesAdmin:
		return s.Admin()
	}
	return true
}

// Areas says which paths of an app belong to its website and which to its
// admin panel. An entry covers the path itself and everything below it; "/"
// is the home page alone. The longest entry that covers a path decides.
type Areas struct {
	Site  []string
	Admin []string
	// Both are paths every domain opens, for exceptions below the other two:
	// an invoice that customers open from a link below the admin's path.
	// Paths in no list open everywhere too.
	Both []string
}

// Of is the part of the app a path belongs to: ServesSite, ServesAdmin, or
// ServesAll for what every domain opens.
func (a Areas) Of(path string) Serves {
	area, longest := ServesAll, 0
	for _, l := range []struct {
		is    Serves
		paths []string
	}{{ServesAll, a.Both}, {ServesSite, a.Site}, {ServesAdmin, a.Admin}} {
		for _, p := range l.paths {
			if len(p) > longest && covers(p, path) {
				area, longest = l.is, len(p)
			}
		}
	}
	return area
}

func covers(prefix, path string) bool {
	if prefix == "/" {
		return path == "/" || path == ""
	}
	prefix = strings.TrimSuffix(prefix, "/")
	return prefix != "" && (path == prefix || strings.HasPrefix(path, prefix+"/"))
}
