/** The width every block is drawn at for a report: an A4 page's text column at 96 dpi. */
export const BLOCK_STAGE_WIDTH = 820

/** The light theme's selector in index.css; the report is always printed in it. */
const LIGHT_THEME_SELECTOR = /^:root\[data-theme=["']light["']\]$/

/**
 * The light theme's custom properties, read from the loaded stylesheets, so a
 * stage draws in the light palette whatever theme the page is in. Captured
 * paints are resolved from computed styles, so this is what the report gets.
 */
export function lightThemeProperties(sheets: Iterable<CSSStyleSheet> = typeof document === 'undefined' ? [] : [...document.styleSheets]): Map<string, string> {
  const properties = new Map<string, string>()
  const visit = (rules: CSSRuleList) => {
    for (const rule of [...rules]) {
      if (rule instanceof CSSStyleRule) {
        if (!rule.selectorText.split(',').some(selector => LIGHT_THEME_SELECTOR.test(selector.trim()))) continue
        for (const name of [...rule.style]) {
          if (name.startsWith('--')) properties.set(name, rule.style.getPropertyValue(name).trim())
        }
      } else if (typeof CSSMediaRule !== 'undefined' && rule instanceof CSSMediaRule) {
        // A media query (print, a narrow screen) is not the light theme itself.
        continue
      } else if ('cssRules' in rule) {
        // Other grouping rules (layers, supports) apply as written.
        visit((rule as CSSGroupingRule).cssRules)
      }
    }
  }
  for (const sheet of sheets) {
    try {
      visit(sheet.cssRules)
    } catch {
      // A stylesheet from another origin cannot be read; the theme is not in one.
    }
  }
  return properties
}

/** Resolves after layout has settled: fonts loaded and two frames drawn. */
export async function stageSettled(): Promise<void> {
  try {
    await document.fonts?.ready
  } catch {
    // Font loading is best effort; text still draws in a fallback font.
  }
  await new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())))
}
