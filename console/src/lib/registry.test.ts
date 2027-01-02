import { describe, expect, it } from 'vitest';
import { cut, countWord, shortHash, stateView, yesNoWord } from './registry';

describe('registry words', () => {
    it('shows the state the controller reported and never turns a missing one into a yes', () => {
        expect(stateView('Approved')).toEqual({ state: 'ready', word: 'Approved' });
        expect(stateView('Retired').state).toBe('refused');
        expect(stateView('Draft').word).toBe('Draft');
        expect(stateView('Deprecated').word).toBe('Deprecated');
        expect(stateView('Lapsed').word).toBe('Lapsed');
        expect(stateView('unknown')).toEqual({ state: 'paused', word: 'Unknown' });
        expect(stateView('')).toEqual({ state: 'paused', word: 'Unknown' });
        // a word that is not one of the five is not passed on as a state
        expect(stateView('<script>alert(1)</script>')).toEqual({ state: 'paused', word: 'Unknown' });
    });
    it('says unknown for a count the controller did not write', () => {
        expect(countWord(null)).toBe('unknown');
        expect(countWord(undefined)).toBe('unknown');
        expect(countWord(0)).toBe('0');
        expect(countWord(12)).toBe('12');
    });
    it('reads a condition status as a word', () => {
        expect(yesNoWord('True')).toBe('Yes');
        expect(yesNoWord('False')).toBe('No');
        expect(yesNoWord('unknown')).toBe('Unknown');
        expect(yesNoWord('')).toBe('Unknown');
    });
    it('cuts a hash and a long text, and keeps the whole text for the title', () => {
        expect(shortHash('sha256:' + 'ab'.repeat(32))).toBe('sha256:abababababab');
        expect(shortHash('')).toBe('unknown');
        expect(cut('short', 10)).toEqual({ text: 'short', cut: false });
        const c = cut('x'.repeat(50), 10);
        expect(c.cut).toBe(true);
        expect(c.text.length).toBeLessThanOrEqual(11);
        expect(c.text.endsWith('…')).toBe(true);
    });
});
