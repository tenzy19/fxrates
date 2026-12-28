import assert from 'node:assert/strict'
import { test } from 'node:test'

import { formatMinor, formatRate, parseAmount, rateLine } from './static/money.js'

// Неразрывные пробелы в ожидаемых строках заменены обычными, чтобы их было видно.
const plain = (text) => text.replace(/\u00a0/g, ' ')

test('сумма переводится в минимальные единицы своей валюты', () => {
  const cases = [
    ['100,50', 2, 10050n],
    ['100.5', 2, 10050n],
    ['100,', 2, 10000n],
    ['0', 2, 0n],
    ['007', 2, 700n],
    ['1 000 000,01', 2, 100000001n],
    ['1\u00a0000\u202f000', 2, 100000000n],
    ['10050', 0, 10050n], // вона: копеек нет
    ['100,00', 0, 100n],
    ['1,234', 3, 1234n], // кувейтский динар
    ['1,2340', 3, 1234n],
    ['-5', 2, -500n], // отказать должен сервис
    ['12345678901234567890', 2, 1234567890123456789000n], // больше 2^53, без потерь
  ]
  for (const [text, digits, minor] of cases) {
    assert.deepEqual(parseAmount(text, digits), { minor }, `${text}, знаков: ${digits}`)
  }
})

test('лишние знаки не отбрасываются молча', () => {
  for (const [text, digits] of [['100,50', 0], ['0,001', 2], ['1,2345', 3]]) {
    assert.deepEqual(parseAmount(text, digits), { error: 'digits' }, `${text}, знаков: ${digits}`)
  }
})

test('не число — не сумма', () => {
  for (const text of ['', ' ', 'abc', '1e5', '1,2,3', '1.000,50', ',5', '--5', '+5', '٣']) {
    assert.deepEqual(parseAmount(text, 2), { error: 'format' }, text)
  }
})

test('результат показывается со знаками своей валюты', () => {
  const cases = [
    [4590137, 2, '45 901,37'],
    [344112, 2, '3 441,12'],
    [16196, 0, '16 196'],
    [1234, 3, '1,234'],
    [5, 2, '0,05'],
    [5, 3, '0,005'],
    [0, 2, '0,00'],
    [0, 0, '0'],
    [1e15, 2, '10 000 000 000 000,00'],
  ]
  for (const [minor, digits, want] of cases) {
    assert.equal(plain(formatMinor(minor, digits)), want)
  }
})

test('курс показывается так, как его прислал сервис', () => {
  assert.equal(plain(formatRate('1473.08')), '1 473,08')
  assert.equal(plain(formatRate('0.0225')), '0,0225')
  assert.equal(plain(formatRate('429')), '429')
})

test('подпись под суммой учитывает, за сколько единиц дан курс', () => {
  const kzt = { currency: 'KZT', rate: '1', quant: 1 }
  const usd = { currency: 'USD', rate: '456.73', quant: 1 }
  const eur = { currency: 'EUR', rate: '488.52', quant: 1 }
  const krw = { currency: 'KRW', rate: '34.24', quant: 100 }
  const irr = { currency: 'IRR', rate: '2.25', quant: 10000 }

  assert.equal(plain(rateLine(usd, kzt)), '1 USD = 456,73 KZT')
  assert.equal(plain(rateLine(kzt, usd)), '1 USD = 456,73 KZT')
  assert.equal(plain(rateLine(irr, kzt)), '10 000 IRR = 2,25 KZT')
  assert.equal(plain(rateLine(usd, eur)), '1 USD ≈ 0,934926 EUR')
  assert.equal(plain(rateLine(krw, usd)), '100 KRW ≈ 0,0749677 USD')
  assert.equal(plain(rateLine(usd, krw)), '1 USD ≈ 1 333,91 KRW')
})
