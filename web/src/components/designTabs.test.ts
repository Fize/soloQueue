import { beforeEach, describe, expect, it } from 'vitest'
import type { FileInfo } from '@/types'
import {
  ACTIVE_TABS_KEY,
  LEGACY_ACTIVE_TAB_KEY,
  SKETCH_TAB,
  chooseActiveTab,
  filterDesignFiles,
  loadActiveTab,
  saveActiveTab,
} from './designTabs'

function file(path: string, isDir = false): FileInfo {
  const name = path.split('/').pop() ?? path
  const dot = name.lastIndexOf('.')
  return { name, path, ext: dot >= 0 ? name.slice(dot) : '', isDir } as FileInfo
}

describe('designTabs', () => {
  beforeEach(() => localStorage.clear())

  it('remembers the active tab per design directory', () => {
    saveActiveTab('/a/.soloqueue/design', '/a/.soloqueue/design/x.html')
    saveActiveTab('/b/.soloqueue/design', SKETCH_TAB)

    expect(loadActiveTab('/a/.soloqueue/design')).toBe('/a/.soloqueue/design/x.html')
    expect(loadActiveTab('/b/.soloqueue/design')).toBe(SKETCH_TAB)
    expect(loadActiveTab('/c/.soloqueue/design')).toBeNull()
  })

  it('drops the legacy global key and survives corrupt storage', () => {
    localStorage.setItem(LEGACY_ACTIVE_TAB_KEY, '/other/.soloqueue/design/x.html')
    localStorage.setItem(ACTIVE_TABS_KEY, '{not json')

    expect(loadActiveTab('/a/.soloqueue/design')).toBeNull()
    expect(localStorage.getItem(LEGACY_ACTIVE_TAB_KEY)).toBeNull()
  })

  it('keeps only previewable files', () => {
    const files = filterDesignFiles([
      file('/d/a.html'), file('/d/b.htm'), file('/d/c.sketch'), file('/d/d.css'), file('/d/sub.html', true),
    ])
    expect(files.map((f) => f.name)).toEqual(['a.html', 'b.htm', 'c.sketch'])
  })

  describe('chooseActiveTab', () => {
    const files = [file('/d/s.sketch'), file('/d/page.html')]

    it('never returns a path outside the listing', () => {
      expect(chooseActiveTab('/elsewhere/x.html', [], true)).toBe(SKETCH_TAB)
      expect(chooseActiveTab('/elsewhere/x.html', [], false)).toBe(SKETCH_TAB)
      expect(chooseActiveTab('/elsewhere/x.html', files, true)).toBe('/d/page.html')
    })

    it('restores a remembered file that still exists', () => {
      expect(chooseActiveTab('/d/s.sketch', files, true)).toBe('/d/s.sketch')
    })

    it('opens the first HTML page in project sessions', () => {
      expect(chooseActiveTab(null, files, true)).toBe('/d/page.html')
      expect(chooseActiveTab(SKETCH_TAB, files, true)).toBe('/d/page.html')
    })

    it('keeps the sketchpad in non-project sessions', () => {
      expect(chooseActiveTab(null, files, false)).toBe(SKETCH_TAB)
      expect(chooseActiveTab('/d/gone.html', files, false)).toBe('/d/s.sketch')
    })
  })
})
