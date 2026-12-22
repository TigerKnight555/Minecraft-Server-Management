import { test } from 'node:test'
import assert from 'node:assert/strict'
import { parseCron, toCron, describe, fmtNext, defaultSchedule } from './schedule.js'

test('describe: verständlicher Text statt Cron', () => {
  for (const [cron, text] of [
    ['30 4 * * *', 'täglich um 04:30'],
    ['0 6 * * 1-5', 'Mo–Fr um 06:00'],
    ['5 18 * * 0,6', 'am Wochenende um 18:05'],
    ['0 3 * * MON,thu', 'Mo, Do um 03:00'],
    ['0 * * * *', 'stündlich'],
    ['15 */6 * * *', 'alle 6 Stunden (Minute 15)'],
  ]) assert.equal(describe(cron), text)
})

test('Unbekanntes bleibt unverändert als Cron-Ausdruck', () => {
  for (const cron of ['0 4 1 * *', '*/5 * * * *', '0 4,16 * * *', '0 */5 * * *', '0 */6 * * 1', '0 4 * 6 *', '@daily', '0 4 * * 5-1', '0 25 * * *']) {
    assert.equal(parseCron(cron).mode, 'cron', cron)
    assert.equal(toCron(parseCron(cron)), cron)
    assert.equal(describe(cron), cron)
  }
})

test('hin und zurück bleibt der Zeitpunkt gleich', () => {
  for (const cron of ['30 4 * * *', '0 0 * * 0', '5 18 * * 0,6', '15 */6 * * *', '0 * * * *']) {
    assert.equal(toCron(parseCron(cron)), cron)
  }
  assert.equal(toCron(parseCron('0 6 * * 1-5')), '0 6 * * 1,2,3,4,5')
})

test('unvollständige Eingabe ergibt keinen Ausdruck', () => {
  assert.equal(toCron({ ...defaultSchedule(), days: [] }), '')
  assert.equal(toCron({ ...defaultSchedule(), time: '' }), '')
})

test('fmtNext', () => {
  const now = new Date(2026, 11, 31, 12, 0)
  assert.equal(fmtNext(new Date(2026, 11, 31, 18, 5).toISOString(), now), 'heute 18:05')
  assert.equal(fmtNext(new Date(2027, 0, 1, 4, 30).toISOString(), now), 'morgen 04:30')
  assert.match(fmtNext(new Date(2027, 0, 4, 4, 30).toISOString(), now), /04\.01\.?, 04:30/)
  assert.equal(fmtNext(undefined, now), '')
})
