// Суммы на странице, как и в сервисе, — целые числа в минимальных единицах.
// Сколько у валюты знаков после запятой, говорит сервис: встроенная в браузер
// таблица отличается от него, например, для форинта.

const space = '\u00a0'

// parseAmount переводит ввод «1 000,50» в минимальные единицы. Лишние знаки не
// отбрасывает и не округляет, а сообщает о них: молча менять сумму нельзя.
export function parseAmount(text, digits) {
  const match = /^(-?)(\d+)(?:[.,](\d*))?$/.exec(text.replace(/\s/g, ''))
  if (!match) return { error: 'format' }

  const [, sign, whole, fraction = ''] = match
  const significant = fraction.replace(/0+$/, '')
  if (significant.length > digits) return { error: 'digits' }
  return { minor: BigInt(sign + whole + significant.padEnd(digits, '0')) }
}

// formatMinor показывает минимальные единицы как сумму: 4590137 — это «45 901,37».
export function formatMinor(minor, digits) {
  const text = String(minor).padStart(digits + 1, '0')
  const point = text.length - digits
  return group(text.slice(0, point)) + (digits > 0 ? ',' + text.slice(point) : '')
}

// formatRate показывает курс из ответа: "1473.08" — это «1 473,08».
export function formatRate(rate) {
  const [whole, fraction] = rate.split('.')
  return group(whole) + (fraction ? ',' + fraction : '')
}

// rateLine описывает курс пары. Нацбанк публикует курсы только к тенге, поэтому
// для остальных пар число приблизительное: сервис считает точной дробью.
export function rateLine(from, to) {
  if (to.currency === 'KZT') return published(from)
  if (from.currency === 'KZT') return published(to)

  const value = Number(from.rate) / (Number(to.rate) / to.quant)
  const text = value.toLocaleString('ru-RU', { maximumSignificantDigits: 6 })
  return `${group(String(from.quant))} ${from.currency} ≈ ${text} ${to.currency}`
}

function published({ currency, rate, quant }) {
  return `${group(String(quant))} ${currency} = ${formatRate(rate)} KZT`
}

function group(whole) {
  return whole.replace(/\B(?=(\d{3})+$)/g, space)
}
