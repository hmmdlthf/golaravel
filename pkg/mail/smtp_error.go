package mail

import (
	"errors"
	"net/textproto"
)

// Stage is how far an SMTP conversation came before it failed.
type Stage string

const (
	StageConnect   Stage = "connect"   // the server can't be reached
	StageEncrypt   Stage = "encrypt"   // no secure connection
	StageSignIn    Stage = "sign-in"   // the username or password is refused
	StageSender    Stage = "sender"    // the From address is refused
	StageRecipient Stage = "recipient" // a To, Cc or Bcc address is refused
	StageMessage   Stage = "message"   // the message itself is refused, or was cut off
)

// SMTPError is a failed Send or Check of an SMTPDriver.
type SMTPError struct {
	Stage Stage
	Err   error
}

func (e *SMTPError) Error() string { return e.Err.Error() }
func (e *SMTPError) Unwrap() error { return e.Err }

// NotAccepted reports that nobody got the message of err and that the sending
// account is the reason, so sending it from another account can't deliver it
// twice and may work. It is false for refused recipients, and when the
// connection broke off during the message, as the server may have it.
func NotAccepted(err error) bool {
	var e *SMTPError
	if !errors.As(err, &e) {
		return false
	}
	switch e.Stage {
	case StageConnect, StageEncrypt, StageSignIn, StageSender:
		return true
	case StageMessage:
		var answer *textproto.Error
		return errors.As(e.Err, &answer)
	}
	return false
}
