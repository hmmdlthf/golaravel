package backup

import (
	"errors"
	"net/url"
	"strings"
)

// withDatabase is a connection string for another database on the same
// server. A later dbname in a keyword string wins over an earlier one.
func withDatabase(conn, name string) (string, error) {
	if strings.HasPrefix(conn, "postgres://") || strings.HasPrefix(conn, "postgresql://") {
		u, err := url.Parse(conn)
		if err != nil {
			return "", errors.New("backup: the database URL can't be read") // without the URL: it may hold a password
		}
		u.Path, u.RawPath = "/"+name, ""
		return u.String(), nil
	}
	if !strings.Contains(conn, "=") {
		return name, nil // just a database name
	}
	return conn + " dbname=" + name, nil
}
