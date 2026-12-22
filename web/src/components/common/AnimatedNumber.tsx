import { useEffect, useState, useRef } from 'react';
import { animate } from 'motion/react';

interface AnimatedNumberProps {
    value: string | number | undefined;
    duration?: number;
}

function getPrefersReducedMotion(): boolean {
    return typeof window !== 'undefined'
        && typeof window.matchMedia === 'function'
        && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

export function AnimatedNumber({ value, duration = 800 }: AnimatedNumberProps) {
    const isPlaceholder = value === undefined || value === null || value === '-';
    const numericValue = isPlaceholder
        ? null
        : typeof value === 'string'
            ? parseFloat(value.replace(/,/g, ''))
            : value;
    const isValidNumber = numericValue !== null && !Number.isNaN(numericValue);

    const [displayValue, setDisplayValue] = useState(() => (isValidNumber ? numericValue : 0));
    const [prefersReducedMotion, setPrefersReducedMotion] = useState(getPrefersReducedMotion);
    const prevValueRef = useRef(isValidNumber ? numericValue : 0);

    useEffect(() => {
        if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return;
        const mediaQuery = window.matchMedia('(prefers-reduced-motion: reduce)');
        const handleChange = (event: MediaQueryListEvent) => setPrefersReducedMotion(event.matches);
        mediaQuery.addEventListener('change', handleChange);
        return () => mediaQuery.removeEventListener('change', handleChange);
    }, []);

    useEffect(() => {
        if (!isValidNumber || numericValue === null) {
            prevValueRef.current = 0;
            return;
        }

        if (prefersReducedMotion) {
            prevValueRef.current = numericValue;
            return;
        }

        if (prevValueRef.current === numericValue) {
            const rafId = requestAnimationFrame(() => setDisplayValue(numericValue));
            return () => cancelAnimationFrame(rafId);
        }

        const controls = animate(prevValueRef.current, numericValue, {
            duration: duration / 1000, // motion/react uses seconds
            ease: 'easeOut',
            onUpdate: (latest) => {
                setDisplayValue(latest);
                prevValueRef.current = latest;
            },
        });

        return () => controls.stop();
    }, [isValidNumber, numericValue, duration, prefersReducedMotion]);

    if (isPlaceholder) {
        return <span className="tabular-nums">-</span>;
    }

    if (!isValidNumber || numericValue === null) {
        return <span className="tabular-nums">{String(value)}</span>;
    }

    const shownValue = prefersReducedMotion ? numericValue : displayValue;
    const shouldShowDecimals = typeof value === 'string'
        ? value.includes('.')
        : !Number.isInteger(value);
    const decimalPlaces = shouldShowDecimals ? 2 : 0;

    const formattedValue = shownValue.toLocaleString('en-US', {
        minimumFractionDigits: decimalPlaces,
        maximumFractionDigits: decimalPlaces,
    });

    return <span className="tabular-nums">{formattedValue}</span>;
}
