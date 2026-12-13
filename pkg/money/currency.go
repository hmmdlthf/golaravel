package money

import "strings"

// Currency is one ISO 4217 currency: its code, a display symbol and how
// many minor-unit decimals it uses (JPY 0, USD 2, KWD 3).
type Currency struct {
	Code     string
	Symbol   string
	Decimals int
}

// Lookup finds an active ISO 4217 currency by code, case-insensitively.
func Lookup(code string) (Currency, bool) {
	c, ok := currencies[strings.ToUpper(strings.TrimSpace(code))]
	return c, ok
}

// decimals returns the currency's decimals, 2 when the code is unknown.
func decimals(code string) int {
	if c, ok := Lookup(code); ok {
		return c.Decimals
	}
	return 2
}

func cur(code, symbol string, dec int) Currency { return Currency{code, symbol, dec} }

var currencies = func() map[string]Currency {
	m := map[string]Currency{}
	for _, c := range []Currency{
		cur("AED", "د.إ", 2), cur("AFN", "؋", 2), cur("ALL", "L", 2), cur("AMD", "֏", 2), cur("ANG", "ƒ", 2),
		cur("AOA", "Kz", 2), cur("ARS", "$", 2), cur("AUD", "A$", 2), cur("AWG", "ƒ", 2), cur("AZN", "₼", 2),
		cur("BAM", "KM", 2), cur("BBD", "$", 2), cur("BDT", "৳", 2), cur("BGN", "лв", 2), cur("BHD", ".د.ب", 3),
		cur("BIF", "FBu", 0), cur("BMD", "$", 2), cur("BND", "$", 2), cur("BOB", "Bs.", 2), cur("BRL", "R$", 2),
		cur("BSD", "$", 2), cur("BTN", "Nu.", 2), cur("BWP", "P", 2), cur("BYN", "Br", 2), cur("BZD", "$", 2),
		cur("CAD", "C$", 2), cur("CDF", "FC", 2), cur("CHF", "CHF", 2), cur("CLP", "$", 0), cur("CNY", "¥", 2),
		cur("COP", "$", 2), cur("CRC", "₡", 2), cur("CUP", "$", 2), cur("CVE", "$", 2), cur("CZK", "Kč", 2),
		cur("DJF", "Fdj", 0), cur("DKK", "kr", 2), cur("DOP", "$", 2), cur("DZD", "د.ج", 2), cur("EGP", "E£", 2),
		cur("ERN", "Nfk", 2), cur("ETB", "Br", 2), cur("EUR", "€", 2), cur("FJD", "$", 2), cur("FKP", "£", 2),
		cur("GBP", "£", 2), cur("GEL", "₾", 2), cur("GHS", "₵", 2), cur("GIP", "£", 2), cur("GMD", "D", 2),
		cur("GNF", "FG", 0), cur("GTQ", "Q", 2), cur("GYD", "$", 2), cur("HKD", "HK$", 2), cur("HNL", "L", 2),
		cur("HTG", "G", 2), cur("HUF", "Ft", 2), cur("IDR", "Rp", 2), cur("ILS", "₪", 2), cur("INR", "₹", 2),
		cur("IQD", "ع.د", 3), cur("IRR", "﷼", 2), cur("ISK", "kr", 0), cur("JMD", "$", 2), cur("JOD", "د.ا", 3),
		cur("JPY", "¥", 0), cur("KES", "KSh", 2), cur("KGS", "сом", 2), cur("KHR", "៛", 2), cur("KMF", "CF", 0),
		cur("KRW", "₩", 0), cur("KWD", "د.ك", 3), cur("KYD", "$", 2), cur("KZT", "₸", 2), cur("LAK", "₭", 2),
		cur("LBP", "ل.ل", 2), cur("LKR", "Rs", 2), cur("LRD", "$", 2), cur("LSL", "L", 2), cur("LYD", "ل.د", 3),
		cur("MAD", "د.م.", 2), cur("MDL", "L", 2), cur("MGA", "Ar", 2), cur("MKD", "ден", 2), cur("MMK", "K", 2),
		cur("MNT", "₮", 2), cur("MOP", "MOP$", 2), cur("MRU", "UM", 2), cur("MUR", "₨", 2), cur("MVR", "Rf", 2),
		cur("MWK", "MK", 2), cur("MXN", "$", 2), cur("MYR", "RM", 2), cur("MZN", "MT", 2), cur("NAD", "$", 2),
		cur("NGN", "₦", 2), cur("NIO", "C$", 2), cur("NOK", "kr", 2), cur("NPR", "₨", 2), cur("NZD", "NZ$", 2),
		cur("OMR", "ر.ع.", 3), cur("PAB", "B/.", 2), cur("PEN", "S/", 2), cur("PGK", "K", 2), cur("PHP", "₱", 2),
		cur("PKR", "₨", 2), cur("PLN", "zł", 2), cur("PYG", "₲", 0), cur("QAR", "ر.ق", 2), cur("RON", "lei", 2),
		cur("RSD", "дин", 2), cur("RUB", "₽", 2), cur("RWF", "FRw", 0), cur("SAR", "ر.س", 2), cur("SBD", "$", 2),
		cur("SCR", "₨", 2), cur("SDG", "ج.س.", 2), cur("SEK", "kr", 2), cur("SGD", "S$", 2), cur("SHP", "£", 2),
		cur("SLE", "Le", 2), cur("SOS", "Sh", 2), cur("SRD", "$", 2), cur("SSP", "£", 2), cur("STN", "Db", 2),
		cur("SYP", "£", 2), cur("SZL", "L", 2), cur("THB", "฿", 2), cur("TJS", "SM", 2), cur("TMT", "m", 2),
		cur("TND", "د.ت", 3), cur("TOP", "T$", 2), cur("TRY", "₺", 2), cur("TTD", "$", 2), cur("TWD", "NT$", 2),
		cur("TZS", "TSh", 2), cur("UAH", "₴", 2), cur("UGX", "USh", 0), cur("USD", "$", 2), cur("UYU", "$", 2),
		cur("UZS", "сўм", 2), cur("VES", "Bs.", 2), cur("VND", "₫", 0), cur("VUV", "VT", 0), cur("WST", "T", 2),
		cur("XAF", "FCFA", 0), cur("XCD", "$", 2), cur("XOF", "CFA", 0), cur("XPF", "₣", 0), cur("YER", "﷼", 2),
		cur("ZAR", "R", 2), cur("ZMW", "ZK", 2), cur("ZWL", "$", 2),
	} {
		m[c.Code] = c
	}
	return m
}()
