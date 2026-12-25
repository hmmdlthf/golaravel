package money

import (
	"fmt"
	"math"
	"strings"
)

var (
	ones = strings.Fields("Zero One Two Three Four Five Six Seven Eight Nine Ten Eleven Twelve Thirteen Fourteen Fifteen Sixteen Seventeen Eighteen Nineteen")
	tens = strings.Fields("- - Twenty Thirty Forty Fifty Sixty Seventy Eighty Ninety")
)

// Words writes an amount in English words, as on invoices and cheques:
// 1250.5 LKR is "LKR One Thousand Two Hundred Fifty and 50/100". Amounts
// of a quadrillion and more give "".
func Words(amount float64, code string) string {
	dec := decimals(code)
	pow := math.Pow10(dec)
	units := math.Round(math.Abs(amount) * pow)
	if math.IsNaN(units) || units >= 1e15*pow {
		return ""
	}
	whole, part := int64(units)/int64(pow), int64(units)%int64(pow)
	out := intWords(whole)
	if amount < 0 && units > 0 {
		out = "Minus " + out
	}
	if part > 0 {
		out += fmt.Sprintf(" and %0*d/%d", dec, part, int64(pow))
	}
	return strings.TrimSpace(strings.ToUpper(code) + " " + out)
}

func intWords(n int64) string {
	if n == 0 {
		return ones[0]
	}
	var out []string
	for _, s := range []struct {
		size int64
		name string
	}{{1e12, "Trillion"}, {1e9, "Billion"}, {1e6, "Million"}, {1e3, "Thousand"}, {1, ""}} {
		g := n / s.size
		n %= s.size
		if g == 0 {
			continue
		}
		if g >= 100 {
			out = append(out, ones[g/100], "Hundred")
			g %= 100
		}
		if g >= 20 {
			out = append(out, tens[g/10])
			g %= 10
		}
		if g > 0 {
			out = append(out, ones[g])
		}
		if s.name != "" {
			out = append(out, s.name)
		}
	}
	return strings.Join(out, " ")
}
