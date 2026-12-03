import { useQuery } from '@tanstack/react-query'
import { applicationNameQuery } from '../api/queries'
import { useText, type Translate } from '../i18n'

/** The app's name and its one-character mark, as the header and the browser tab show them. */
export type ProductName = { name: string; mark: string }

/**
 * The Platform API's display name wins (one name in every language, the same as the Dashboard);
 * without one the built-in copy names the app in the viewer's language.
 */
export function productName(displayName: string | null | undefined, t: Translate): ProductName {
  const name = displayName?.trim()
  if (!name) return { name: t('contacts.product'), mark: t('contacts.productMark') }
  return { name, mark: Array.from(name)[0] }
}

/** Reads the name the root route prefetched (`applicationNameQuery`); never suspends. */
export function useProductName(): ProductName {
  const { t } = useText()
  const { data } = useQuery(applicationNameQuery)
  return productName(data, t)
}
