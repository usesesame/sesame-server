import { date } from '../../lib/format'
import { formatMinorAmount } from '../../lib/labels'

export type RefundAction = 'refund_keep' | 'refund_end'
export type RefundPreview = { payment: { invoiceId: string; status: string; amountMinor: number; refundableMinor: number; currency: string; paidAt?: string; disputed: boolean; alreadyRefunded: boolean; refundablePayments: number }; periodEnd?: string; withdrawn: boolean; canKeepSync: boolean }
export type RefundAnswer = { refund: { action: RefundAction; amountMinor: number; currency: string; alreadyRefunded: boolean; refundPending: boolean; keepUntil?: string } }

export function refundBlocked(preview: RefundPreview) {
  const payment = preview.payment
  if (preview.withdrawn) return 'The person withdrew from this purchase, and the withdrawal refunds every payment.'
  if (payment.alreadyRefunded) return 'This payment was already refunded from the console.'
  if (payment.status !== 'paid' || payment.amountMinor <= 0) return 'The latest invoice has no payment to refund.'
  if (payment.refundablePayments === 0) return 'The latest invoice has no payment Stripe can refund.'
  if (payment.refundablePayments > 1) return 'This invoice was paid in more than one part, so refund it in the Stripe dashboard.'
  if (payment.disputed) return 'This payment is disputed, so it is returned through the dispute.'
  if (payment.refundableMinor <= 0) return 'Stripe shows this payment as refunded already.'
  return ''
}

export function refundPaymentLine(preview: RefundPreview) {
  const payment = preview.payment
  const paid = `${formatMinorAmount(payment.amountMinor, payment.currency)} paid ${date(payment.paidAt)}`
  return payment.refundableMinor < payment.amountMinor ? `${paid}, of which ${formatMinorAmount(payment.refundableMinor, payment.currency)} is left to refund` : paid
}

export function refundSentence(answer: RefundAnswer['refund']) {
  if (answer.alreadyRefunded && answer.refundPending) return 'That payment is already being refunded, so nothing changed.'
  if (answer.alreadyRefunded) return 'That payment was already refunded, so nothing changed.'
  const amount = formatMinorAmount(answer.amountMinor, answer.currency)
  const sync = answer.action !== 'refund_keep' ? 'The plan ends when Stripe confirms the cancel.' : `Sync keeps working until ${date(answer.keepUntil)}.`
  return answer.refundPending
    ? `The refund of ${amount} is recorded, and Sesame keeps asking Stripe until it goes through. ${sync}`
    : `Refunded ${amount}. ${sync}`
}
