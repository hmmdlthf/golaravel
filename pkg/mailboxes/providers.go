package mailboxes

import "slices"

// Provider is an email company whose server is known, so that people only
// type their address and password.
type Provider struct {
	Key, Label string
	Host       string // "": the owner types the server
	Port       int
	Encryption string
	// AppPassword: the password is one made for apps, not the usual one.
	AppPassword bool
	// Help says what to prepare; Refused is shown when the sign-in fails.
	Help, Refused string
}

// OtherProvider is the key of an account on any other server, such as a
// mailbox that comes with a website's hosting.
const OtherProvider = "other"

// Providers are the email companies to choose from, OtherProvider first.
var Providers = []Provider{
	{Key: OtherProvider, Label: "My own domain or another company",
		Help: "For a mailbox from your web hosting (cPanel, Plesk) or any other company. Ask them for the outgoing mail server (SMTP)."},
	{Key: "google", Label: "Gmail or Google Workspace", Host: "smtp.gmail.com", Port: 465, Encryption: "tls", AppPassword: true,
		Help:    "Use an app password: turn on 2-Step Verification in your Google account, then make one at myaccount.google.com/apppasswords. Google limits how many emails an account sends in a day.",
		Refused: "Google refused the sign-in. Use an app password from myaccount.google.com/apppasswords, not your usual password."},
	{Key: "microsoft", Label: "Microsoft 365", Host: "smtp.office365.com", Port: 587, Encryption: "starttls",
		Help:    "Whoever manages your Microsoft 365 must allow Authenticated SMTP for this mailbox. Microsoft has it switched off unless they turn it on.",
		Refused: "Microsoft refused the sign-in. Check the password, and ask whoever manages your Microsoft 365 to allow Authenticated SMTP for this mailbox."},
	{Key: "zoho", Label: "Zoho Mail", Host: "smtppro.zoho.com", Port: 465, Encryption: "tls",
		Help:    "For addresses on your own domain at zoho.com. With two-factor sign-in, make an app password in your Zoho account. If your Zoho account isn't at zoho.com, choose My own domain and type the server your Zoho settings show.",
		Refused: "Zoho refused the sign-in. With two-factor sign-in you need an app password from your Zoho account."},
}

// ProviderOf finds a provider by its key.
func ProviderOf(key string) (Provider, bool) {
	i := slices.IndexFunc(Providers, func(p Provider) bool { return p.Key == key })
	if i < 0 {
		return Provider{}, false
	}
	return Providers[i], true
}
