import { describe, expect, test } from 'bun:test'
import type { Translate } from '../i18n'
import { productName } from './use-product-name'

const builtin: Record<string, string> = { 'contacts.product': 'Contacts', 'contacts.productMark': 'C' }
const t = ((id: string) => builtin[id] ?? id) as Translate

describe('productName', () => {
  test('the Platform API display name wins in every language, its first character is the mark', () => {
    expect(productName('名刺・連絡先', t)).toEqual({ name: '名刺・連絡先', mark: '名' })
    expect(productName('  Sales cards ', t)).toEqual({ name: 'Sales cards', mark: 'S' })
  })

  test('without a display name the built-in copy names the app', () => {
    for (const missing of [null, undefined, '', '   ']) expect(productName(missing, t)).toEqual({ name: 'Contacts', mark: 'C' })
  })

  test('the mark is a whole code point, not half a surrogate pair', () => {
    expect(productName('𠮷野名刺', t).mark).toBe('𠮷')
  })
})
