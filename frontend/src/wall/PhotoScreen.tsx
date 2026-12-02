import { CornerClock } from './Clock';

// One photo, letterboxed on black; one that can't be loaded moves on at once
export default function PhotoScreen({ id, onError }: { id: string; onError: () => void }) {
    return (
        <div className="wall-black relative h-full">
            <img src={`/api/wall/photos/${id}`} alt="" className="h-full w-full object-contain" onError={onError} />
            <CornerClock />
        </div>
    );
}
