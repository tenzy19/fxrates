import { formatMinor, formatRate, parseAmount, rateLine } from './money.js'

const $ = (id) => document.getElementById(id)

const firstDate = '1999-07-01' // раньше курсов нет
const daysAhead = 30 // дальше сервис не спрашивает Нацбанк
const popular = ['USD', 'EUR', 'RUB', 'CNY', 'GBP']

// Тенге в ответе сервиса нет: все курсы даны к нему.
const tenge = { currency: 'KZT', name: 'ТЕНГЕ', rate: '1', quant: 1, digits: 2 }

const state = {
  date: null, // null — сегодня, тогда дата в запрос не попадает
  from: 'USD',
  to: 'KZT',
  rates: new Map([['KZT', tenge]]),
  answer: '', // ответ, по которому построена таблица
}

// ---- Запросы ----

let pending = new AbortController()
let timer

// refresh спрашивает сервис заново. Курсы запрашиваются каждый раз, хотя обычно не
// меняются: они приходят из кеша, зато таблица и результат всегда об одном и том же.
async function refresh() {
  clearTimeout(timer)
  pending.abort()
  pending = new AbortController()
  const { signal } = pending

  showDate()
  const slow = setTimeout(showWaiting, 250)
  try {
    const rates = await get('/v1/rates', state.date ? { date: state.date } : {}, signal)
    $('list').hidden = !rates.ok
    if (!rates.ok) {
      showFailure(rates)
      return
    }
    showRates(rates)

    // Если число знаков неизвестно, сервис всё равно откажет, и сумма не важна.
    const amount = parseAmount($('amount').value, state.rates.get(state.from)?.digits ?? 2)
    if (amount.error) {
      showBadAmount(amount.error)
      return
    }
    const query = { from: state.from, to: state.to, amount: String(amount.minor) }
    if (state.date) query.date = state.date
    const converted = await get('/v1/convert', query, signal)
    if (converted.ok) showResult(converted)
    else showFailure(converted, amount.minor)
  } catch (error) {
    if (!signal.aborted) throw error
  } finally {
    clearTimeout(slow)
    if (!signal.aborted) $('hero').classList.remove('waiting')
  }
}

function refreshLater(delay) {
  clearTimeout(timer)
  timer = setTimeout(refresh, delay)
}

async function get(route, query, signal) {
  const search = new URLSearchParams(query).toString()
  const path = search ? `${route}?${search}` : route
  const started = performance.now()
  let status, text
  try {
    const response = await fetch(path, { signal, cache: 'no-store' })
    status = response.status
    text = await response.text()
  } catch (error) {
    if (signal.aborted) throw error
    return { path, ok: false, offline: true }
  }
  signal.throwIfAborted()

  const time = performance.now() - started
  let body = null
  try {
    body = JSON.parse(text)
  } catch {
    // Ответил не сервис, а кто-то перед ним. Покажем как есть.
  }
  return { path, ok: status === 200 && body !== null, status, time, text, body }
}

// ---- Что увидел человек ----

function showWaiting() {
  $('hero').classList.add('waiting')
  $('tag').textContent = 'Ждём ответ'
}

function showResult(reply) {
  const { result, rate_date: date, stale } = reply.body
  setResult(formatMinor(result, state.rates.get(state.to).digits))
  showRateLine()
  setHint(state.from === 'KZT' || state.to === 'KZT' ? 'Официальный курс Нацбанка' : 'Расчёт через тенге')
  showSheetState(date, stale)
  showReply(reply)
}

// showSheetState говорит, что за курс на экране: свежий, на выбранную дату или сохранённый.
function showSheetState(date, stale) {
  if (stale) {
    setState('saved', `Сохранённый курс · ${humanDate(date)}`)
    setNotice(`Свежий курс от Нацбанка получить не удалось. Показан сохранённый за ${humanDate(date)}. Проверяем снова каждые 10 секунд.`)
    refreshLater(10_000) // кнопка тут обманывала бы: после сбоя сервис какое-то время не спрашивает Нацбанк
    return
  }
  setState('fresh', `${state.date ? 'Курс на дату' : 'Свежий курс'} · ${humanDate(date)}`)
  setNotice('')
}

function showFailure(reply, minor) {
  setResult('—')
  showReply(reply)

  const { notice, action, hint } = explain(reply, minor)
  if (hint) {
    // Курсы на месте, не подошли сумма или валюта.
    const sheet = JSON.parse(state.answer)
    showSheetState(sheet.rate_date, sheet.stale)
    showRateLine()
    setHint(hint, true)
    return
  }
  setState('missing', reply.offline ? 'Нет связи с сервисом' : `Курса нет · ${humanDate(state.date ?? today())}`)
  setNotice(notice, action)
  $('rate').textContent = ''
  setHint('')
}

const retry = { label: 'Повторить', run: refresh }
const showToday = { label: 'Показать сегодняшний курс', run: () => setDate(today()) }

// explain переводит ответ сервиса на человеческий язык. Ошибка в сумме или валюте
// попадает в hint, под поля, остальное — в notice, над ними.
function explain({ offline, status, body }, minor) {
  if (offline) return { notice: 'Сервис не отвечает. Проверьте, что он запущен.', action: retry }

  const day = humanDate(state.date ?? today())
  const pair = [state.from, state.to]
  switch (body?.code) {
    case 'rates_not_found':
      if (!state.date) return { notice: 'На сегодня курса у Нацбанка нет.', action: retry }
      return {
        notice: state.date > today() ? `Курс на ${day} ещё не опубликован.` : `Курса за ${day} у Нацбанка нет.`,
        action: showToday,
      }
    case 'invalid_date':
      return { notice: 'Такой даты сервис не знает.', action: showToday }
    case 'source_unavailable':
      return { notice: `Нацбанк не отвечает, а сохранённого курса за ${day} нет.`, action: retry }
    case 'busy':
      return { notice: 'Сервис уже запрашивает у Нацбанка много других дат. Попробуйте через секунду.', action: retry }
    case 'invalid_amount':
      return { hint: minor < 0n ? 'Сумма не может быть меньше нуля' : 'Сумма или результат больше предела сервиса' }
    case 'unknown_currency':
      return { hint: `За ${day} нет курса ${pair.find((code) => !state.rates.has(code)) ?? ''}` }
    case 'currency_not_supported': {
      const code = pair.find((code) => state.rates.get(code)?.digits === null) ?? ''
      return { hint: `${code} нельзя пересчитать: неизвестно, сколько у неё знаков после запятой` }
    }
    default:
      return {
        notice: `Ошибка сервиса ${status}.` + (body?.request_id ? ` Номер запроса для поиска в логе: ${body.request_id}.` : ''),
        action: retry,
      }
  }
}

// showBadAmount объясняет, почему сумму нельзя отправить. Прошлый ответ сервиса
// остаётся на экране бледным: он не об этой сумме.
function showBadAmount(error) {
  const sheet = JSON.parse(state.answer)
  showSheetState(sheet.rate_date, sheet.stale)
  setResult('—')
  showRateLine()

  const { digits } = state.rates.get(state.from)
  if ($('amount').value.trim() === '') setHint('Введите сумму')
  else if (error === 'format') setHint('Сумма — это число, например 100,50', true)
  else if (digits === 0) setHint(`У ${state.from} нет дробной части, введите целую сумму`, true)
  else setHint(`У ${state.from} не больше ${digits} знаков после запятой`, true)

  $('response').classList.add('idle')
  $('code').hidden = true
  $('time').textContent = 'запрос не отправлен'
  $('copy').disabled = true
}

function showReply({ path, ok, offline, status, time, text, body }) {
  $('response').classList.remove('idle')
  $('code').hidden = false
  $('code').textContent = offline ? 'нет ответа' : status
  $('code').classList.toggle('bad', !ok)
  $('time').textContent = offline ? '' : time < 1 ? 'быстрее 1 мс' : `за ${Math.round(time).toLocaleString('ru-RU')} мс`
  $('path').textContent = path
  $('body').textContent = offline ? '' : body === null ? text : JSON.stringify(body, null, 2)
  $('command').hidden = true
  $('copy-label').textContent = 'Скопировать curl'
  $('copy').disabled = false
}

function showRateLine() {
  const from = state.rates.get(state.from)
  const to = state.rates.get(state.to)
  $('rate').textContent = from && to ? rateLine(from, to) : ''
}

function setState(name, tag) {
  $('hero').dataset.state = name
  $('tag').textContent = tag
}

function setNotice(text, action) {
  $('notice').hidden = text === ''
  // Тот же текст не пишем заново: программа чтения с экрана повторила бы его вслух.
  if ($('notice-text').textContent !== text) $('notice-text').textContent = text
  $('notice-action').hidden = !action
  if (!action) return
  $('notice-action').textContent = action.label
  $('notice-action').onclick = action.run
}

function setHint(text, bad = false) {
  $('hint').textContent = text
  $('hint').classList.toggle('bad', bad)
  $('amount').setAttribute('aria-invalid', bad)
}

function setResult(text) {
  $('result').textContent = text
  fit($('result'))
}

// fit уменьшает шрифт, пока длинная сумма не поместится целиком: обрезанное число
// выглядит как другое, меньшее.
function fit(element) {
  element.style.fontSize = ''
  let size = parseFloat(getComputedStyle(element).fontSize)
  while (element.scrollWidth > element.clientWidth && size > 8) {
    size -= 0.5
    element.style.fontSize = `${size}px`
  }
}

// ---- Таблица и списки валют ----

function showRates(reply) {
  if (reply.text === state.answer) return // то же самое, незачем сбивать прокрутку и открытый список
  state.answer = reply.text
  state.rates = new Map([tenge, ...reply.body.rates].map((rate) => [rate.currency, rate]))

  const codes = [...state.rates.keys()].sort(byPopularity)
  for (const side of ['from', 'to']) {
    const select = $(side).querySelector('select')
    // Выбранной валюты на эту дату может не быть. Не подменяем её молча.
    const missing = state.rates.has(state[side]) ? [] : [state[side]]
    select.replaceChildren(...[...missing, ...codes].map((code) => new Option(`${code} · ${nameOf(code)}`, code)))
  }
  showPair()

  const template = $('row').content.firstElementChild
  $('rows').replaceChildren(...codes.filter((code) => code !== 'KZT').map((code) => {
    const { rate, quant } = state.rates.get(code)
    const row = template.cloneNode(true)
    row.dataset.search = searchable(`${code} ${nameOf(code)} ${state.rates.get(code).name}`)
    row.querySelector('.flag').textContent = flagOf(code)
    row.querySelector('b').textContent = code
    row.querySelector('.muted').textContent = nameOf(code)
    row.cells[1].textContent = quant.toLocaleString('ru-RU')
    row.cells[2].textContent = formatRate(rate)
    const button = row.querySelector('button')
    button.setAttribute('aria-label', `Перевести ${code} в тенге`)
    button.onclick = () => convertFrom(code)
    return row
  }))
  search()
}

function byPopularity(a, b) {
  const place = (code) => ['KZT', ...popular].indexOf(code) + 1 || Infinity
  return place(a) - place(b) || a.localeCompare(b)
}

function search() {
  const wanted = searchable($('search').value.trim())
  let found = 0
  for (const row of $('rows').rows) {
    row.hidden = !row.dataset.search.includes(wanted)
    if (!row.hidden) found++
  }
  $('nothing').hidden = found > 0
  $('count').textContent = wanted ? `Найдено: ${found} из ${$('rows').rows.length}` : `Всего валют: ${found}`
}

function searchable(text) {
  return text.toLowerCase().replaceAll('ё', 'е')
}

function convertFrom(code) {
  choose('from', code)
  if (state.to !== 'KZT') choose('to', 'KZT')
  const calm = matchMedia('(prefers-reduced-motion: reduce)').matches
  scrollTo({ top: 0, behavior: calm ? 'auto' : 'smooth' })
  $('amount').focus({ preventScroll: true })
  $('amount').select()
}

function choose(side, code) {
  const other = side === 'from' ? 'to' : 'from'
  if (state[other] === code) state[other] = state[side]
  state[side] = code
  showPair()
  refresh()
}

function showPair() {
  for (const side of ['from', 'to']) {
    const box = $(side)
    box.querySelector('.flag').textContent = flagOf(state[side])
    box.querySelector('.code').textContent = state[side]
    box.querySelector('select').value = state[side]
  }
}

const currencyNames = new Intl.DisplayNames('ru', { type: 'currency', fallback: 'none' })

// Нацбанк пишет названия как «ЮЖНО-КОРЕЙСКИХ ВОН», поэтому берём их из браузера.
// Исчезнувших валют, например немецкой марки, браузер может не знать.
function nameOf(code) {
  const name = currencyNames.of(code) ?? state.rates.get(code)?.name.toLowerCase() ?? code
  return name[0].toUpperCase() + name.slice(1)
}

// Первые две буквы кода валюты — это код страны, из них и складывается флаг.
// Коды на X, например XDR, стране не принадлежат.
function flagOf(code) {
  if (code.startsWith('X')) return '🌐'
  const letters = [...code.slice(0, 2)].map((letter) => 0x1f1e6 + letter.charCodeAt(0) - 65)
  return String.fromCodePoint(...letters)
}

// ---- Дата ----

// today — сегодняшний день в Алматы, по нему живёт и сервис.
function today() {
  return new Intl.DateTimeFormat('sv-SE', { timeZone: 'Asia/Almaty' }).format()
}

function addDays(date, days) {
  const moved = new Date(`${date}T00:00:00Z`)
  moved.setUTCDate(moved.getUTCDate() + days)
  return moved.toISOString().slice(0, 10)
}

function humanDate(date) {
  const options = { day: 'numeric', month: 'long', year: 'numeric', timeZone: 'UTC' }
  return new Date(`${date}T00:00:00Z`).toLocaleDateString('ru-RU', options).replace(/\s*г\.$/, '')
}

function setDate(date) {
  state.date = date === today() ? null : date
  $('date').value = date
  refresh()
}

function showDate() {
  const date = state.date ?? today()
  const last = addDays(today(), daysAhead)
  // Пока человек набирает дату, поле не трогаем.
  if (document.activeElement !== $('date')) $('date').value = date
  $('date').min = firstDate
  $('date').max = last
  $('previous').disabled = date <= firstDate
  $('next').disabled = date >= last
  $('today').disabled = state.date === null
}

// ---- Команда curl и окно API ----

let copied

async function copyCommand() {
  const command = `curl '${location.origin}${$('path').textContent}'`
  clearTimeout(copied)
  try {
    await navigator.clipboard.writeText(command)
  } catch {
    // Без HTTPS буфер обмена доступен только на localhost, и браузер может его запретить.
    $('command').value = command
    $('command').hidden = false
    $('command').select()
    $('copy-label').textContent = 'Скопируйте ниже'
    return
  }
  $('command').hidden = true
  $('copy-label').textContent = 'Скопировано'
  copied = setTimeout(() => { $('copy-label').textContent = 'Скопировать curl' }, 2000)
}

function openAPI() {
  const day = state.date ? `date=${state.date}` : ''
  const foreign = state.from === 'KZT' ? state.to : state.from
  const paths = [
    `/v1/rates${day && `?${day}`}`,
    `/v1/rates/${foreign}${day && `?${day}`}`,
    `/v1/convert?from=${state.from}&to=${state.to}&amount=10050${day && `&${day}`}`,
    '/readyz',
    '/metrics',
  ]
  $('examples').replaceChildren(...paths.map((path) => {
    const link = document.createElement('a')
    link.href = path
    link.target = '_blank'
    link.textContent = path
    const item = document.createElement('li')
    item.append(link)
    return item
  }))
  $('api').showModal()
}

// ---- Запуск ----

for (let i = 0; i < 70; i++) {
  const path = document.createElementNS('http://www.w3.org/2000/svg', 'path')
  path.setAttribute('d', `M${i * 4} -60 C 440 ${330 - i * 5}, 355 ${i * 6 - 220}, 740 ${115 + i * 4}`)
  $('waves').append(path)
}

$('amount').oninput = () => {
  fit($('amount'))
  refreshLater(200)
}
for (const side of ['from', 'to']) {
  $(side).querySelector('select').onchange = (event) => choose(side, event.target.value)
}
$('swap').onclick = () => choose('from', state.to)
$('date').onchange = (event) => {
  const date = event.target.value || today()
  state.date = date === today() ? null : date
  refreshLater(400) // год набирают по цифре, и каждая даёт новую дату
}
$('previous').onclick = () => setDate(addDays(state.date ?? today(), -1))
$('next').onclick = () => setDate(addDays(state.date ?? today(), 1))
$('today').onclick = () => setDate(today())
$('search').oninput = search
$('copy').onclick = copyCommand
$('api-open').onclick = openAPI
$('api-close').onclick = () => $('api').close()
addEventListener('resize', () => {
  fit($('amount'))
  fit($('result'))
})

showPair()
refresh()
