package api

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
)

// The Help center embeds the Markdown sources dashboard/src/helpContent.ts
// lists into the dashboard bundle (pkg/api/static, one chunk per document).
// A document edited without rebuilding the bundle leaves the shipped Help
// stale: this test fails then.

var (
	helpSourcePattern = regexp.MustCompile(`'\.\./\.\./([^']+\.md)'`)
	helpChunkPattern  = regexp.MustCompile("(?s)^var \\w+=([`'\"])(.*)([`'\"]);export\\{\\w+ as default\\};?\\s*$")
)

// decodeJavaScriptString undoes the escapes of a minified JavaScript string
// or template literal: \n and the other control escapes, \xHH, \uXXXX
// (surrogate pairs too), \u{...}, a backslash before a newline (a
// continuation), and a backslash before any other character.
func decodeJavaScriptString(body string) string {
	var out strings.Builder
	runes := []rune(body)
	hex := func(digits []rune) (rune, bool) {
		value, err := strconv.ParseUint(string(digits), 16, 32)
		return rune(value), err == nil
	}
	for i := 0; i < len(runes); i++ {
		if runes[i] != '\\' || i+1 == len(runes) {
			out.WriteRune(runes[i])
			continue
		}
		i++
		switch c := runes[i]; c {
		case 'n':
			out.WriteByte('\n')
		case 't':
			out.WriteByte('\t')
		case 'r':
			out.WriteByte('\r')
		case 'b':
			out.WriteByte('\b')
		case 'f':
			out.WriteByte('\f')
		case 'v':
			out.WriteByte('\v')
		case '0':
			out.WriteByte(0)
		case '\n':
		case 'x':
			if i+2 < len(runes) {
				if value, ok := hex(runes[i+1 : i+3]); ok {
					out.WriteRune(value)
					i += 2
					continue
				}
			}
			out.WriteRune(c)
		case 'u':
			if i+1 < len(runes) && runes[i+1] == '{' {
				end := i + 2
				for end < len(runes) && runes[end] != '}' {
					end++
				}
				if value, ok := hex(runes[i+2 : end]); ok && end < len(runes) {
					out.WriteRune(value)
					i = end
					continue
				}
			}
			if i+4 < len(runes) {
				if value, ok := hex(runes[i+1 : i+5]); ok {
					i += 4
					if value >= 0xD800 && value < 0xDC00 && i+6 < len(runes) && runes[i+1] == '\\' && runes[i+2] == 'u' {
						if low, ok := hex(runes[i+3 : i+7]); ok && low >= 0xDC00 && low < 0xE000 {
							out.WriteRune(utf16.DecodeRune(value, low))
							i += 6
							continue
						}
					}
					out.WriteRune(value)
					continue
				}
			}
			out.WriteRune(c)
		default:
			out.WriteRune(c)
		}
	}
	return out.String()
}

func TestHelpBundleMatchesTheDocuments(t *testing.T) {
	list, err := os.ReadFile(filepath.Join("..", "..", "dashboard", "src", "helpContent.ts"))
	if err != nil {
		t.Fatal(err)
	}
	assets, err := os.ReadDir(filepath.Join("static", "assets"))
	if err != nil {
		t.Skipf("no dashboard bundle: %v", err)
	}
	sources := helpSourcePattern.FindAllStringSubmatch(string(list), -1)
	if len(sources) == 0 {
		t.Fatal("no Help sources found in helpContent.ts")
	}
	for _, source := range sources {
		document, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(source[1])))
		if err != nil {
			t.Errorf("%s: %v", source[1], err)
			continue
		}
		base := strings.TrimSuffix(path.Base(source[1]), ".md")
		chunk := regexp.MustCompile(`^` + regexp.QuoteMeta(base) + `-[A-Za-z0-9_-]+\.js$`)
		found, fresh := false, false
		for _, asset := range assets {
			if !chunk.MatchString(asset.Name()) {
				continue
			}
			content, err := os.ReadFile(filepath.Join("static", "assets", asset.Name()))
			if err != nil {
				t.Fatal(err)
			}
			match := helpChunkPattern.FindStringSubmatch(string(content))
			if match == nil || match[1] != match[3] {
				continue
			}
			found = true
			if decodeJavaScriptString(match[2]) == string(document) {
				fresh = true
				break
			}
		}
		switch {
		case !found:
			t.Errorf("%s: no Help chunk %s-*.js in the dashboard bundle", source[1], base)
		case !fresh:
			t.Errorf("%s changed since the dashboard bundle was built: rebuild it (cd dashboard && npm run build) and stage pkg/api/static", source[1])
		}
	}
}
