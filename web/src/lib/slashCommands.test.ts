import { describe, expect, it } from 'vitest'
import { slashCommandName } from './slashCommands'

describe('slashCommandName', () => {
  it('follows the backend interception rules', () => {
    expect(slashCommandName('/cancel')).toBe('cancel')
    expect(slashCommandName('  /CANCEL 2 ')).toBe('cancel')
    expect(slashCommandName('/?')).toBe('help')
    expect(slashCommandName('/model p:m high')).toBe('model')
    expect(slashCommandName('/clear\nmore')).toBeNull()
    expect(slashCommandName('please /clear')).toBeNull()
    expect(slashCommandName('//clear')).toBeNull()
    expect(slashCommandName('/my-skill do it')).toBeNull()
    expect(slashCommandName('/clearx')).toBeNull()
  })
})
