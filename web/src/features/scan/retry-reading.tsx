import { useMutation, useQueryClient } from '@tanstack/react-query'
import { RotateCw } from 'lucide-react'
import { useState } from 'react'
import { contactsApi, JAPAN_READER, readerName, visionReader, type BusinessCard, type ReadApproval } from '../../api/contacts'
import { invalidateContacts } from '../../api/queries'
import { useText } from '../../i18n'
import { ActionError, Button } from '../../ui'
import { JapanApprovalDialog } from './japan-approval'

/**
 * Reads a stored card again. Application Vision readers ask for a fresh
 * confirmation every time. Render it only while the card can be read and key it
 * by `extractor`, so an open confirmation goes away with the state it was asked for.
 */
export function RetryReading({ card, extractor, errorClassName }: { card: BusinessCard; extractor: string; errorClassName?: string }) {
  const { t } = useText()
  const client = useQueryClient()
  const [asking, setAsking] = useState(false)
  const fictional = visionReader(extractor)
  const japan = extractor === JAPAN_READER
  const retry = useMutation({
    mutationFn: (approval: ReadApproval | undefined) => contactsApi.cards.retryOcr(card.id, approval),
    onSuccess: () => invalidateContacts(client),
  })
  const start = () => {
    if (japan) setAsking(true)
    else if (!fictional || window.confirm(t('contacts.scan.confirmFictional', { model: readerName(fictional) }))) retry.mutate(fictional)
  }
  return (
    <>
      <Button size="sm" icon={<RotateCw />} loading={retry.isPending} onClick={start}>
        {t(japan && card.ocrState === 'unavailable' ? 'contacts.japan.read' : 'contacts.ocr.retry')}
      </Button>
      {retry.isError ? <ActionError error={retry.error} className={errorClassName} /> : null}
      {japan ? (
        <JapanApprovalDialog
          open={asking}
          title={t('contacts.japan.retryTitle')}
          ocrAvailable
          onRead={() => {
            setAsking(false)
            retry.mutate(JAPAN_READER)
          }}
          onCancel={() => setAsking(false)}
        >
          <img src={card.imageUrl} alt={t('contacts.scan.cardImage')} className="max-h-56 w-full rounded-lg border border-line bg-stone-100 object-contain" />
        </JapanApprovalDialog>
      ) : null}
    </>
  )
}
