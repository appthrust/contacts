import { describe, expect, test } from 'bun:test'
import type { ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { I18nProvider } from '../../i18n'
import { JAPAN_READING_FACTS, JapanApprovalActions, JapanFacts, waitingFor } from './japan-approval'

const render = (node: ReactNode, language: 'ja' | 'en' = 'ja') => renderToStaticMarkup(<I18nProvider language={language}>{node}</I18nProvider>)
const nothing = () => {}
/** The visible label of every button, in order. */
const labels = (html: string) => [...html.matchAll(/<button[^>]*>(.*?)<\/button>/g)].map((match) => match[1]!.replace(/<[^>]*>/g, ''))

describe('Japan image approval', () => {
  test('an upload offers AI reading and storing without AI; without a usable reader only storing is left', () => {
    expect(labels(render(<JapanApprovalActions ocrAvailable onRead={nothing} onManual={nothing} onCancel={nothing} />))).toEqual([
      'キャンセル',
      'AI を使わずに保存',
      '承認済み：AI で読み取る',
    ])
    expect(labels(render(<JapanApprovalActions ocrAvailable={false} onRead={nothing} onManual={nothing} onCancel={nothing} />, 'en'))).toEqual(['Cancel', 'Store without AI'])
  })

  test('images waiting for approval are dropped when the reader or its availability changes, and do not return when it changes back', () => {
    const asked = { extractor: 'haiku-jp-vision', ocrAvailable: true, files: [new File(['fixture'], 'card.png', { type: 'image/png' })] }
    expect(waitingFor(asked, 'haiku-jp-vision', true)).toBe(asked)
    const otherReader = waitingFor(asked, 'haiku-vision', true)
    expect(otherReader.files).toEqual([])
    expect(waitingFor(otherReader, 'haiku-jp-vision', true).files).toEqual([])
    const off = waitingFor(asked, 'haiku-jp-vision', false)
    expect(off.files).toEqual([])
    expect(waitingFor(off, 'haiku-jp-vision', true).files).toEqual([])
  })

  test('a retry cannot be answered with manual storage', () => {
    expect(labels(render(<JapanApprovalActions ocrAvailable onRead={nothing} onCancel={nothing} />, 'en'))).toEqual(['Cancel', 'Approved: read with AI'])
  })

  test('both languages separate Bedrock retention from what the Project database keeps and guarantee nothing absolute', () => {
    const ja = render(<JapanFacts ids={JAPAN_READING_FACTS} />)
    for (const text of ['AI Gateway', 'Claude Haiku 5.5', '東京・大阪', '「none」', 'データベースに保存されます', 'AWS のすべての運用記録']) expect(ja).toContain(text)
    const en = render(<JapanFacts ids={JAPAN_READING_FACTS} />, 'en')
    for (const text of ['AI Gateway', 'Claude Haiku 5.5', 'Tokyo and Osaka', '“none”', 'Contacts database', 'AWS operational records']) expect(en).toContain(text)
  })
})
