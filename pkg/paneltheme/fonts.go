package paneltheme

import "strings"

// Font is a font themes can use, with the files an app that draws its own
// text (Flutter on the web) loads: TrueType, weights 400, 600 and 700, from
// Google Fonts. All are under the SIL Open Font License.
type Font struct {
	Name  string
	About string
	Files []string
}

// FindFont returns a font by its name, in any case.
func FindFont(name string) (Font, bool) {
	for _, f := range Fonts {
		if strings.EqualFold(f.Name, strings.TrimSpace(name)) {
			return f, true
		}
	}
	return Font{}, false
}

const files = "https://fonts.gstatic.com/s/"

// Fonts are the fonts themes can use. The addresses hold a version and keep
// working when Google publishes a newer one.
var Fonts = []Font{
	{"Inter", "Clean and neutral", []string{
		files + "inter/v21/UcCO3FwrK3iLTeHuS_nVMrMxCp50SjIw2boKoduKmMEVuLyfMZg.ttf",
		files + "inter/v21/UcCO3FwrK3iLTeHuS_nVMrMxCp50SjIw2boKoduKmMEVuGKYMZg.ttf",
		files + "inter/v21/UcCO3FwrK3iLTeHuS_nVMrMxCp50SjIw2boKoduKmMEVuFuYMZg.ttf",
	}},
	{"Plus Jakarta Sans", "Modern and open", []string{
		files + "plusjakartasans/v12/LDIbaomQNQcsA88c7O9yZ4KMCoOg4IA6-91aHEjcWuA_qU7NSg.ttf",
		files + "plusjakartasans/v12/LDIbaomQNQcsA88c7O9yZ4KMCoOg4IA6-91aHEjcWuA_d0nNSg.ttf",
		files + "plusjakartasans/v12/LDIbaomQNQcsA88c7O9yZ4KMCoOg4IA6-91aHEjcWuA_TknNSg.ttf",
	}},
	{"Poppins", "Round and geometric", []string{
		files + "poppins/v24/pxiEyp8kv8JHgFVrFJA.ttf",
		files + "poppins/v24/pxiByp8kv8JHgFVrLEj6V1s.ttf",
		files + "poppins/v24/pxiByp8kv8JHgFVrLCz7V1s.ttf",
	}},
	{"Source Sans 3", "Plain and easy to read", []string{
		files + "sourcesans3/v20/nwpBtKy2OAdR1K-IwhWudF-R9QMylBJAV3Bo8Ky461EN.ttf",
		files + "sourcesans3/v20/nwpBtKy2OAdR1K-IwhWudF-R9QMylBJAV3Bo8Kxm7FEN.ttf",
		files + "sourcesans3/v20/nwpBtKy2OAdR1K-IwhWudF-R9QMylBJAV3Bo8Kxf7FEN.ttf",
	}},
	{"Nunito", "Soft and friendly", []string{
		files + "nunito/v32/XRXI3I6Li01BKofiOc5wtlZ2di8HDLshRTM.ttf",
		files + "nunito/v32/XRXI3I6Li01BKofiOc5wtlZ2di8HDGUmRTM.ttf",
		files + "nunito/v32/XRXI3I6Li01BKofiOc5wtlZ2di8HDFwmRTM.ttf",
	}},
	{"DM Sans", "Simple, slightly round", []string{
		files + "dmsans/v17/rP2tp2ywxg089UriI5-g4vlH9VoD8CmcqZG40F9JadbnoEwAopxhTg.ttf",
		files + "dmsans/v17/rP2tp2ywxg089UriI5-g4vlH9VoD8CmcqZG40F9JadbnoEwAfJthTg.ttf",
		files + "dmsans/v17/rP2tp2ywxg089UriI5-g4vlH9VoD8CmcqZG40F9JadbnoEwARZthTg.ttf",
	}},
	{"Manrope", "Modern and technical", []string{
		files + "manrope/v23/xn7_YHE41ni1AdIRqAuZuw1Bx9mbZk79FO_F.ttf",
		files + "manrope/v23/xn7_YHE41ni1AdIRqAuZuw1Bx9mbZk4jE-_F.ttf",
		files + "manrope/v23/xn7_YHE41ni1AdIRqAuZuw1Bx9mbZk4aE-_F.ttf",
	}},
	{"IBM Plex Sans", "Precise and businesslike", []string{
		files + "ibmplexsans/v23/zYXGKVElMYYaJe8bpLHnCwDKr932-G7dytD-Dmu1swZSAXcomDVmadSD6llzAA.ttf",
		files + "ibmplexsans/v23/zYXGKVElMYYaJe8bpLHnCwDKr932-G7dytD-Dmu1swZSAXcomDVmadSDNF5zAA.ttf",
		files + "ibmplexsans/v23/zYXGKVElMYYaJe8bpLHnCwDKr932-G7dytD-Dmu1swZSAXcomDVmadSDDV5zAA.ttf",
	}},
	{"Lora", "A warm serif", []string{
		files + "lora/v37/0QI6MX1D_JOuGQbT0gvTJPa787weuyJG.ttf",
		files + "lora/v37/0QI6MX1D_JOuGQbT0gvTJPa787zAvCJG.ttf",
		files + "lora/v37/0QI6MX1D_JOuGQbT0gvTJPa787z5vCJG.ttf",
	}},
	{"Playfair Display", "An elegant serif for titles", []string{
		files + "playfairdisplay/v40/nuFvD-vYSZviVYUb_rj3ij__anPXJzDwcbmjWBN2PKdFvUDQ.ttf",
		files + "playfairdisplay/v40/nuFvD-vYSZviVYUb_rj3ij__anPXJzDwcbmjWBN2PKebukDQ.ttf",
		files + "playfairdisplay/v40/nuFvD-vYSZviVYUb_rj3ij__anPXJzDwcbmjWBN2PKeiukDQ.ttf",
	}},
}
