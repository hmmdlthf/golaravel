package translation

import "github.com/hmmdlthf/golaravel/pkg/context"

func init() {
	context.SetTranslator(defaultTranslator)
}
