import { Keyboard, ScanLine } from 'lucide-react'
import type { KeyboardEvent, ReactNode } from 'react'
import type { MessageId } from '../../copy'
import { useText } from '../../i18n'
import { Button, Dialog } from '../../ui'

/** What happens to an image the member lets the AI read. */
export const JAPAN_READING_FACTS: readonly MessageId[] = [
  'contacts.japan.processing',
  'contacts.japan.retention',
  'contacts.japan.storage',
  'contacts.japan.limits',
]

export function JapanFacts({ ids }: { ids: readonly MessageId[] }) {
  const { t } = useText()
  return (
    <ul className="grid list-disc gap-1.5 pl-4">
      {ids.map((id) => (
        <li key={id}>{t(id)}</li>
      ))}
    </ul>
  )
}

/** Images waiting for approval, and the reader state the member was asked about. */
export type WaitingImages = { extractor: string; ocrAvailable: boolean; files: File[] }

/**
 * An approval only answers the question that was shown: once the reader or its
 * availability changes, the images are dropped and must be chosen again.
 * Returns the same object while nothing changed.
 */
export function waitingFor(waiting: WaitingImages, extractor: string, ocrAvailable: boolean): WaitingImages {
  if (waiting.extractor === extractor && waiting.ocrAvailable === ocrAvailable) return waiting
  return { extractor, ocrAvailable, files: [] }
}

type Actions = {
  /** `me.ocr.available`: configured and not off. It does not prove that the gateway permits the image. */
  ocrAvailable: boolean
  onRead: () => void
  /** Stores the image without any AI request. Uploads offer it; a retry cannot. */
  onManual?: () => void
  onCancel: () => void
}

/**
 * The Japan build's approval for the images of one upload or one retry. Nothing
 * is sent until the member picks an action; closing the dialog is a cancel.
 */
export function JapanApprovalDialog({ open, title, children, ...actions }: Actions & { open: boolean; title: string; children: ReactNode }) {
  const { t } = useText()
  const { ocrAvailable, onManual, onCancel } = actions
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onCancel()
      }}
      title={title}
      description={t(!onManual ? 'contacts.japan.confirmRetry' : ocrAvailable ? 'contacts.japan.confirmUpload' : 'contacts.japan.confirmManual')}
      size="lg"
      footer={<JapanApprovalActions {...actions} />}
    >
      <div className="grid gap-4">
        {children}
        <JapanFacts
          ids={
            !ocrAvailable
              ? ['contacts.japan.unavailable', 'contacts.japan.storage']
              : onManual
                ? [...JAPAN_READING_FACTS, 'contacts.japan.manual']
                : JAPAN_READING_FACTS
          }
        />
      </div>
    </Dialog>
  )
}

function preventRepeat(event: KeyboardEvent<HTMLButtonElement>) {
  if (event.repeat && (event.key === 'Enter' || event.key === ' ')) event.preventDefault()
}

export function JapanApprovalActions({ ocrAvailable, onRead, onManual, onCancel }: Actions) {
  const { t } = useText()
  return (
    <>
      <Button onClick={onCancel}>{t('contacts.common.cancel')}</Button>
      {onManual ? (
        <Button tone={ocrAvailable ? 'secondary' : 'primary'} icon={<Keyboard />} onKeyDown={preventRepeat} onClick={(event) => { if (event.detail < 2) onManual() }}>
          {t('contacts.japan.storeOnly')}
        </Button>
      ) : null}
      {ocrAvailable ? (
        <Button tone="primary" icon={<ScanLine />} onKeyDown={preventRepeat} onClick={(event) => { if (event.detail < 2) onRead() }}>
          {t('contacts.japan.approveRead')}
        </Button>
      ) : null}
    </>
  )
}
