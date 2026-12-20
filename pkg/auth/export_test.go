package auth

// VerifyBaseURLForTest exposes the verification base URL to external tests.
func (a *Accounts) VerifyBaseURLForTest() string { return a.verifyBaseURL() }
