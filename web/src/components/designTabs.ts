import type { FileInfo } from "@/types";

/** The always-present blank sketchpad tab. */
export const SKETCH_TAB = 'sketch';

/**
 * Active design tabs keyed by design directory. A single global value let a
 * file path from one project leak into another project's Design Mode, so each
 * design directory remembers its own tab.
 */
export const ACTIVE_TABS_KEY = 'soloqueue_design_active_tabs';
/** Pre-per-directory key; removed on first read. */
export const LEGACY_ACTIVE_TAB_KEY = 'soloqueue_design_active_tab';

const PREVIEWABLE_EXTS = new Set(['.html', '.htm', '.sketch']);

export function filterDesignFiles(list: FileInfo[]): FileInfo[] {
  return list.filter((f) => !f.isDir && PREVIEWABLE_EXTS.has(f.ext));
}

function readTabMap(): Record<string, string> {
  try {
    localStorage.removeItem(LEGACY_ACTIVE_TAB_KEY);
    const raw = localStorage.getItem(ACTIVE_TABS_KEY);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, string>;
    }
  } catch { /* storage is optional */ }
  return {};
}

export function loadActiveTab(designDir: string): string | null {
  const tab = readTabMap()[designDir];
  return typeof tab === 'string' ? tab : null;
}

export function saveActiveTab(designDir: string, tab: string): void {
  try {
    const map = readTabMap();
    map[designDir] = tab;
    localStorage.setItem(ACTIVE_TABS_KEY, JSON.stringify(map));
  } catch { /* storage is optional */ }
}

/**
 * Picks the tab to show for a freshly listed design directory. The result is
 * always either the sketchpad or one of `files`, never a path from elsewhere.
 * Project sessions open their first HTML page instead of the blank sketchpad.
 */
export function chooseActiveTab(
  saved: string | null,
  files: FileInfo[],
  isProject: boolean,
): string {
  if (saved && saved !== SKETCH_TAB && files.some((f) => f.path === saved)) {
    return saved;
  }
  if (files.length === 0) return SKETCH_TAB;
  if (isProject) {
    const firstHtml = files.find((f) => f.ext === '.html' || f.ext === '.htm');
    return (firstHtml ?? files[0]).path;
  }
  // A remembered file that has since disappeared falls forward to the first
  // remaining file; a remembered (or default) sketchpad stays put.
  return saved && saved !== SKETCH_TAB ? files[0].path : SKETCH_TAB;
}
