// Words and small helpers for the Registry page. The page shows what the registry controller decided: nothing here works out whether a version is
// approved. A state the controller did not write, or one that is not one of its five words, is "Unknown".
import type { State } from './types';

export interface StateView {
    state: State;
    word: string;
}

const STATES: Record<string, StateView> = {
    Approved: { state: 'ready', word: 'Approved' },
    Draft: { state: 'pending', word: 'Draft' },
    Deprecated: { state: 'paused', word: 'Deprecated' },
    Lapsed: { state: 'paused', word: 'Lapsed' },
    Retired: { state: 'refused', word: 'Retired' },
};

export function stateView(s: string | undefined): StateView {
    return (s && Object.hasOwn(STATES, s) ? STATES[s] : undefined) ?? { state: 'paused', word: 'Unknown' };
}

/** A count from a status. null or undefined: the controller wrote none, so the page says unknown. */
export function countWord(n: number | null | undefined): string {
    return typeof n === 'number' ? String(n) : 'unknown';
}

/** A condition status as a word. Anything but True and False is Unknown. */
export function yesNoWord(s: string | undefined): string {
    return s === 'True' ? 'Yes' : s === 'False' ? 'No' : 'Unknown';
}

export function shortHash(h: string | undefined): string {
    if (!h) return 'unknown';
    return h.slice(0, 19);
}

/** A long text cut for the table, with a flag so the cell can carry the whole text as its title. */
export function cut(s: string, n: number): { text: string; cut: boolean } {
    const chars = [...s];
    if (chars.length <= n) return { text: s, cut: false };
    return { text: chars.slice(0, n).join('') + '…', cut: true };
}
