import { useEffect, useRef, useState } from 'react';
import { INPUT } from '../ui';
import { commitLater } from './commitLater';

type Props = { value: string; disabled?: boolean; label: string; onCommit: (color: string) => void };

// A colour picker that saves once: the colour shows at once and is saved shortly after the last step of a drag (or
// when the picker goes away).
export default function ColorInput({ value, disabled, label, onCommit }: Props) {
    const [shown, setShown] = useState(value);
    const [outside, setOutside] = useState(value);
    if (value !== outside) {
        // A new value from the server (after saving, or a parent's change)
        setOutside(value);
        setShown(value);
    }
    const commit = useRef(onCommit);
    useEffect(() => {
        commit.current = onCommit;
    }, [onCommit]);
    const later = useRef<ReturnType<typeof commitLater> | null>(null);
    useEffect(() => {
        const l = commitLater(c => commit.current(c));
        later.current = l;
        return l.flush;
    }, []);

    return (
        <input type="color" className={`${INPUT} h-10 w-16 cursor-pointer`} aria-label={label} value={shown} disabled={disabled}
               onChange={(e) => {
                   setShown(e.target.value);
                   later.current?.push(e.target.value);
               }} />
    );
}
