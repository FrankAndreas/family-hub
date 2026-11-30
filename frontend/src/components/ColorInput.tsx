import { useEffect, useState } from 'react';
import { INPUT } from '../ui';
import { commitLater } from './commitLater';

type Props = { value: string; disabled?: boolean; label: string; onCommit: (color: string) => void };

// A colour picker that saves once: the colour shows at once and is saved shortly after the last step of a drag (or
// when the picker goes away).
export default function ColorInput({ value, disabled, label, onCommit }: Props) {
    const [shown, setShown] = useState(value);
    const [outside, setOutside] = useState(value);
    const [later] = useState(() => commitLater(onCommit));
    if (value !== outside) {
        // A new value from the server (after saving, or a parent's change); not while a newer pick is still
        // pending, or the picker would jump back under the person's hand
        setOutside(value);
        if (!later.pending()) setShown(value);
    }
    useEffect(() => {
        later.handler(onCommit);
    }, [later, onCommit]);
    useEffect(() => later.flush, [later]);

    return (
        <input type="color" className={`${INPUT} h-10 w-16 cursor-pointer`} aria-label={label} value={shown} disabled={disabled}
               onChange={(e) => {
                   setShown(e.target.value);
                   later.push(e.target.value);
               }} />
    );
}
