import { describe, expect, it, onTestFinished } from 'vitest'
import { JsonNumber, parseExactJson } from './exactJson'
import { FRACTURED_JSON_MAX_LENGTH, prettifyJson } from './jsonFormat'

describe('parseExactJson', () => {
  it.each([
    '1234567890123456789',
    '-9007199254740993',
    '1e999',
    '1e-999',
    '1E5',
    '1.50',
    '-0',
    '1.0e+3',
    '0.1234567890123456789',
  ])('keeps the text of the number %s', (number) => {
    expect(parseExactJson(number)).toEqual(new JsonNumber(number))
    expect(JSON.stringify(parseExactJson(`{"a":[${number}]}`))).toBe(`{"a":[${number}]}`)
  })

  it.each(['0', '-1', '9007199254740991', '0.1', '1e+21'])('gives a number for %s, which JavaScript writes in the same way', (number) => {
    expect(parseExactJson(number)).toBe(Number(number))
  })

  it.each([
    ['a text that looks like a number', '{"a":"1e999","n1":"n1.50","s":"s"}'],
    ['a key that looks like a number', '{"1e999":1,"n":2}'],
    ['a quote, a colon, and an escape inside a text', String.raw`["\"1.50\":","\\","n\u0031","{\"a\":1.50}"]`],
    ['spaces between the parts', ' { "a" :\n[ true , null ,"x" ] }\t'],
    ['a key that JavaScript treats in a special way', '{"__proto__":{"a":"x"}}'],
    ['the empty forms', '[{},[],"",{"":""}]'],
  ])('reads %s as JSON.parse does, beside a number that it keeps', (_, json) => {
    expect(parseExactJson(json)).toEqual(JSON.parse(json))
    expect(parseExactJson(`[${json},1.50]`)).toEqual([JSON.parse(json), new JsonNumber('1.50')])
    expect(JSON.stringify(parseExactJson(`[${json},1.50]`))).toBe(`[${JSON.stringify(JSON.parse(json))},1.50]`)
  })

  it('takes the last one of a repeated key, as JSON.parse does', () => {
    expect(parseExactJson('{"a":1.50,"a":"x","b":"x","b":2.50}')).toEqual({ a: 'x', b: new JsonNumber('2.50') })
  })

  it.each(['', '{', '1.', '01', '{"a":1.50', '"a', 'NaN'])('throws for %j, which is no JSON', (text) => {
    expect(() => parseExactJson(text)).toThrow(SyntaxError)
  })

  it('reads a very long text', () => {
    const long = 'x\\n'.repeat(5_000_000)
    const read = parseExactJson(`{"a":"${long}","b":1.50}`) as { a: string, b: unknown }
    expect(read.a).toHaveLength(10_000_000)
    expect(read.b).toEqual(new JsonNumber('1.50'))
  })

  it.each([['short', 0], ['long', FRACTURED_JSON_MAX_LENGTH]])('gives a value that prettifyJson writes with each digit, in a %s text', (_, padding) => {
    const formatted = prettifyJson(parseExactJson(`{"id":1234567890123456789,"text":"${'x'.repeat(padding)}"}`))
    expect(formatted).toContain('"id": 1234567890123456789')
  })

  it('writes the number in quotes in an engine that cannot write it as it is', () => {
    const native = Object.getOwnPropertyDescriptor(JSON, 'rawJSON')
    expect.assert(native, 'the engine of the tests has the function')
    Reflect.deleteProperty(JSON, 'rawJSON')
    onTestFinished(() => {
      Object.defineProperty(JSON, 'rawJSON', native)
    })
    expect(JSON.stringify(parseExactJson('{"id":1234567890123456789,"small":5}'))).toBe('{"id":"1234567890123456789","small":5}')
  })
})
