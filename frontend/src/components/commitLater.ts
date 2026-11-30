export const COMMIT_MS = 500;

// Dragging through a colour picker fires a change on every step: the last one is committed COMMIT_MS after the final
// step, or at once on flush (the picker going away). Kept apart from the component so it needs no DOM to test.
export function commitLater(first: (value: string) => void, ms = COMMIT_MS) {
    let onCommit = first;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let pending: string | null = null;
    const flush = () => {
        clearTimeout(timer);
        if (pending !== null) {
            const value = pending;
            pending = null;
            onCommit(value);
        }
    };
    const push = (value: string) => {
        pending = value;
        clearTimeout(timer);
        timer = setTimeout(flush, ms);
    };
    const isPending = () => pending !== null;
    // The latest handler is the one called when the commit fires
    const handler = (next: (value: string) => void) => { onCommit = next; };
    return { push, flush, pending: isPending, handler };
}
