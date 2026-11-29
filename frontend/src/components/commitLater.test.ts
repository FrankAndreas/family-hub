import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { commitLater, COMMIT_MS } from './commitLater';

describe('commitLater', () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it('saves once after the last change', () => {
        const commit = vi.fn();
        const later = commitLater(commit);
        for (const color of ['#111111', '#222222', '#333333']) {
            later.push(color);
            vi.advanceTimersByTime(100);
        }
        expect(commit).not.toHaveBeenCalled();
        vi.advanceTimersByTime(COMMIT_MS);
        expect(commit).toHaveBeenCalledTimes(1);
        expect(commit).toHaveBeenCalledWith('#333333');
    });

    it('saves a pending change when it goes away', () => {
        const commit = vi.fn();
        const later = commitLater(commit);
        later.push('#555555');
        later.flush();
        expect(commit).toHaveBeenCalledWith('#555555');
        vi.advanceTimersByTime(COMMIT_MS);
        expect(commit).toHaveBeenCalledTimes(1);
    });

    it('saves nothing when nothing changed', () => {
        const commit = vi.fn();
        commitLater(commit).flush();
        expect(commit).not.toHaveBeenCalled();
    });

    it('knows whether a change is pending', () => {
        const later = commitLater(() => {});
        expect(later.pending()).toBe(false);
        later.push('#111111');
        expect(later.pending()).toBe(true);
        vi.advanceTimersByTime(COMMIT_MS);
        expect(later.pending()).toBe(false);
    });
});
