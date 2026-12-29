// The full build's control labels centre on their capitals too
// (--control-text-box), like the core build's (controlText.test.ts).
import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

/** The body of `selector`'s rule in a CSS file of the addon's pages. */
function rule(file: string, selector: string): string {
  const css = readFileSync(join(dirname(fileURLToPath(import.meta.url)), '..', 'pages', file), 'utf8')
  const at = css.indexOf(`${selector} {`)
  return at < 0 ? '' : css.slice(at, css.indexOf('}', at))
}

describe('control labels (full build)', () => {
  it('the sources form’s «Advanced» disclosure centres on its capitals', () => {
    expect(rule('Sources.module.css', '.advancedLabel')).toContain('text-box: var(--control-text-box)')
  })
})

// An empty block mutes its own picture. A selector that reaches further also
// paints the icon of the button under it, white on the white primary button.
describe('empty blocks', () => {
  it.each(['pages/Manage.module.css', 'voices/VoiceOverSheet.module.css'])('%s mutes the block’s own picture, not a button’s icon', (file) => {
    const css = readFileSync(join(dirname(fileURLToPath(import.meta.url)), '..', file), 'utf8')
    const block = document.createElement('div')
    block.innerHTML = '<div class="empty"><svg></svg><a><span><svg></svg></span></a></div>'
    const [picture, buttonIcon] = block.querySelectorAll('svg')
    const selectors = [...css.matchAll(/^(\.empty[^{,]*svg)\s*\{/gm)].map((m) => m[1].trim())
    expect(selectors).toHaveLength(1)
    expect(picture.matches(selectors[0])).toBe(true)
    expect(buttonIcon.matches(selectors[0])).toBe(false)
  })
})
