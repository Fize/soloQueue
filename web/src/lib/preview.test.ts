import { describe, expect, it } from 'vitest'
import { previewBelongsTo, previewURL } from './preview'

describe('previewURL', () => {
  it('replaces the leftmost label of the console host', () => {
    expect(previewURL('abcd2345', 'https://soloqueue.gsyshop.example')).toBe('https://p-abcd2345.gsyshop.example/')
    expect(previewURL('abcd2345', 'https://console.example.com:8443/chat?x=1')).toBe('https://p-abcd2345.example.com:8443/')
  })

  it('uses *.localhost for loopback consoles', () => {
    expect(previewURL('abcd2345', 'http://127.0.0.1:57647')).toBe('http://p-abcd2345.localhost:57647/')
    expect(previewURL('abcd2345', 'http://localhost:5173')).toBe('http://p-abcd2345.localhost:5173/')
    expect(previewURL('abcd2345', 'http://[::1]:57647')).toBe('http://p-abcd2345.localhost:57647/')
  })

  it('returns an empty string for an unusable origin', () => {
    expect(previewURL('abcd2345', '')).toBe('')
  })
})

describe('previewBelongsTo', () => {
  it('matches L1 and L2 session ids', () => {
    expect(previewBelongsTo('l1', 'l1')).toBe(true)
    expect(previewBelongsTo('abc', 'l2:abc')).toBe(true)
    expect(previewBelongsTo('abc', 'l2:other')).toBe(false)
    expect(previewBelongsTo(undefined, 'l1')).toBe(false)
  })
})
