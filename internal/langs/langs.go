// Package langs is the allow-list of answer languages the assistant offers
// (the k9w.ai.language preference): a code and its English name. The web app
// keeps the same list in web/src/ai/languages.ts (a test checks they match).
// Only these fixed names ever reach the model's prompt, never a stored value.
package langs

// Auto answers in the language of the question.
const Auto = "auto"

// English is the default.
const English = "en"

// Language is one entry of the list.
type Language struct {
	Code string
	Name string
}

// All is the list, English names in alphabetical order.
var All = []Language{
	{"af", "Afrikaans"},
	{"sq", "Albanian"},
	{"am", "Amharic"},
	{"ar", "Arabic"},
	{"hy", "Armenian"},
	{"az", "Azerbaijani"},
	{"eu", "Basque"},
	{"be", "Belarusian"},
	{"bn", "Bengali"},
	{"bs", "Bosnian"},
	{"bg", "Bulgarian"},
	{"my", "Burmese"},
	{"ca", "Catalan"},
	{"zh-Hans", "Chinese (Simplified)"},
	{"zh-Hant", "Chinese (Traditional)"},
	{"hr", "Croatian"},
	{"cs", "Czech"},
	{"da", "Danish"},
	{"nl", "Dutch"},
	{"en", "English"},
	{"et", "Estonian"},
	{"fil", "Filipino"},
	{"fi", "Finnish"},
	{"fr", "French"},
	{"gl", "Galician"},
	{"ka", "Georgian"},
	{"de", "German"},
	{"el", "Greek"},
	{"gu", "Gujarati"},
	{"ha", "Hausa"},
	{"he", "Hebrew"},
	{"hi", "Hindi"},
	{"hu", "Hungarian"},
	{"is", "Icelandic"},
	{"id", "Indonesian"},
	{"ga", "Irish"},
	{"it", "Italian"},
	{"ja", "Japanese"},
	{"jv", "Javanese"},
	{"kn", "Kannada"},
	{"kk", "Kazakh"},
	{"km", "Khmer"},
	{"ko", "Korean"},
	{"ky", "Kyrgyz"},
	{"lo", "Lao"},
	{"lv", "Latvian"},
	{"lt", "Lithuanian"},
	{"mk", "Macedonian"},
	{"ms", "Malay"},
	{"ml", "Malayalam"},
	{"mt", "Maltese"},
	{"mr", "Marathi"},
	{"mn", "Mongolian"},
	{"ne", "Nepali"},
	{"nb", "Norwegian"},
	{"ps", "Pashto"},
	{"fa", "Persian"},
	{"pl", "Polish"},
	{"pt-BR", "Portuguese (Brazil)"},
	{"pt-PT", "Portuguese (Portugal)"},
	{"pa", "Punjabi"},
	{"ro", "Romanian"},
	{"ru", "Russian"},
	{"sr", "Serbian"},
	{"si", "Sinhala"},
	{"sk", "Slovak"},
	{"sl", "Slovenian"},
	{"so", "Somali"},
	{"es", "Spanish"},
	{"sw", "Swahili"},
	{"sv", "Swedish"},
	{"tg", "Tajik"},
	{"ta", "Tamil"},
	{"te", "Telugu"},
	{"th", "Thai"},
	{"tr", "Turkish"},
	{"tk", "Turkmen"},
	{"uk", "Ukrainian"},
	{"ur", "Urdu"},
	{"uz", "Uzbek"},
	{"vi", "Vietnamese"},
	{"cy", "Welsh"},
	{"xh", "Xhosa"},
	{"yo", "Yoruba"},
	{"zu", "Zulu"},
}

var byCode = func() map[string]string {
	m := make(map[string]string, len(All))
	for _, l := range All {
		m[l.Code] = l.Name
	}
	return m
}()

// Name is the English name of code, "" when code is not in the list.
func Name(code string) string { return byCode[code] }

// Valid reports whether v is a value the preference may hold: Auto or a code of the list.
func Valid(v string) bool { return v == Auto || byCode[v] != "" }
