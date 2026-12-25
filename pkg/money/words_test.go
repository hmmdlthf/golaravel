package money

import "testing"

func TestWords(t *testing.T) {
	for _, c := range []struct {
		v          float64
		code, want string
	}{
		{0, "LKR", "LKR Zero"},
		{1250.5, "lkr", "LKR One Thousand Two Hundred Fifty and 50/100"},
		{1000000, "USD", "USD One Million"},
		{119.999, "LKR", "LKR One Hundred Twenty"},
		{0.05, "LKR", "LKR Zero and 05/100"},
		{-21, "LKR", "LKR Minus Twenty One"},
		{1234.567, "KWD", "KWD One Thousand Two Hundred Thirty Four and 567/1000"},
		{70013, "JPY", "JPY Seventy Thousand Thirteen"},
		{1e15, "LKR", ""},
	} {
		if got := Words(c.v, c.code); got != c.want {
			t.Errorf("%v %s: %q, want %q", c.v, c.code, got, c.want)
		}
	}
}
