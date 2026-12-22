// copyTextToClipboard 优先使用 Clipboard API，不支持或受限时回退至 execCommand 并真实传播失败结果。
export async function copyTextToClipboard(text: string): Promise<void> {
    if (!text) {
        throw new Error('empty');
    }

    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
        try {
            await navigator.clipboard.writeText(text);
            return;
        } catch {
            // 非安全上下文或权限受限时降级至 execCommand。
        }
    }

    if (typeof document !== 'undefined') {
        const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
        const textarea = document.createElement('textarea');
        textarea.value = text;
        textarea.setAttribute('readonly', '');
        textarea.style.position = 'fixed';
        textarea.style.top = '-9999px';
        textarea.style.left = '-9999px';
        textarea.style.opacity = '0';
        document.body.appendChild(textarea);
        try {
            textarea.focus({ preventScroll: true });
            textarea.select();
            textarea.setSelectionRange(0, text.length);
            if (document.execCommand('copy')) {
                return;
            }
        } finally {
            document.body.removeChild(textarea);
            if (previousFocus?.isConnected) {
                previousFocus.focus({ preventScroll: true });
            }
        }
    }

    throw new Error('Copy command failed');
}
