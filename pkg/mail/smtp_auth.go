package mail

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/smtp"
	"strings"
	"syscall"
)

// loginOnly reports that a server takes LOGIN but not PLAIN, such as
// Microsoft 365. ways is what it offers after AUTH.
func loginOnly(ways string) bool {
	login := false
	for _, w := range strings.Fields(strings.ToUpper(ways)) {
		switch w {
		case "PLAIN":
			return false
		case "LOGIN":
			login = true
		}
	}
	return login
}

// loginAuth signs in with AUTH LOGIN, which net/smtp doesn't have.
type loginAuth struct{ username, password, host string }

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && server.Name != "localhost" && server.Name != "127.0.0.1" && server.Name != "::1" {
		return "", nil, errors.New("unencrypted connection")
	}
	if server.Name != a.host {
		return "", nil, errors.New("wrong host name")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(asked []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(string(asked)), ":")) {
	case "username", "user name":
		return []byte(a.username), nil
	case "password":
		return []byte(a.password), nil
	}
	return nil, fmt.Errorf("the server asked for %q", asked)
}

// ErrPrivateServer is returned for a server that SMTPConfig.PublicOnly refuses.
var ErrPrivateServer = errors.New("mail: the server is not on the internet")

// Networks that netip.Addr has no method for: shared addresses of providers,
// 0.0.0.0/8, and the IPv6 forms of IPv4 addresses.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"),
}

// publicOnly is a net.Dialer's Control: it sees the address that is really
// dialled, so a name that changes its address can't get past it.
func publicOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return ErrPrivateServer
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return ErrPrivateServer
		}
	}
	return nil
}
