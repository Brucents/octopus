import React, {
  useCallback,
  useContext,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  motion,
  AnimatePresence,
  MotionConfig,
  Transition,
  Variant,
} from 'motion/react';
import { createPortal } from 'react-dom';
import { cn } from '@/lib/utils';
import { XIcon } from 'lucide-react';
import useClickOutside from '@/hooks/useClickOutside';

// 全局弹窗栈与滚动锁所有者集合，确保嵌套弹窗仅由最顶层处理 Esc/焦点/外部点击，且卸载时不泄露 body 滚动锁。
const openDialogStack: string[] = [];
const scrollLockOwners = new Set<string>();

function registerOpenDialog(id: string) {
  if (!openDialogStack.includes(id)) {
    openDialogStack.push(id);
  }
  scrollLockOwners.add(id);
  document.body.classList.add('overflow-hidden');
}

function unregisterOpenDialog(id: string) {
  const index = openDialogStack.lastIndexOf(id);
  if (index !== -1) {
    openDialogStack.splice(index, 1);
  }
  scrollLockOwners.delete(id);
  if (scrollLockOwners.size === 0) {
    document.body.classList.remove('overflow-hidden');
  }
}

function isTopDialog(id: string) {
  return openDialogStack.length > 0 && openDialogStack[openDialogStack.length - 1] === id;
}

function getFocusableElements(container: HTMLElement | null): HTMLElement[] {
  if (!container) return [];
  const selector = [
    'a[href]',
    'button:not([disabled])',
    'input:not([disabled]):not([type="hidden"])',
    'select:not([disabled])',
    'textarea:not([disabled])',
    '[tabindex]:not([tabindex="-1"])',
  ].join(', ');

  return Array.from(container.querySelectorAll<HTMLElement>(selector)).filter((el) => {
    if (el.hasAttribute('disabled') || el.getAttribute('aria-hidden') === 'true') return false;
    if (el.closest('[inert], [aria-hidden="true"]')) return false;
    const style = window.getComputedStyle(el);
    if (style.display === 'none' || style.visibility === 'hidden') return false;
    return el.offsetWidth > 0 || el.offsetHeight > 0 || el.getClientRects().length > 0;
  });
}

function hasBlockingOverlayAbove(container: HTMLElement | null): boolean {
  const activeElement = document.activeElement as HTMLElement | null;
  const openOverlays = document.querySelectorAll<HTMLElement>(
    '[data-slot="select-content"][data-state="open"], [data-slot="popover-content"][data-state="open"]'
  );
  for (const overlay of openOverlays) {
    if (activeElement && overlay.contains(activeElement)) return true;
    if (container && (container.compareDocumentPosition(overlay) & Node.DOCUMENT_POSITION_FOLLOWING)) {
      return true;
    }
  }
  return false;
}

export type MorphingDialogContextType = {
  isOpen: boolean;
  setIsOpen: React.Dispatch<React.SetStateAction<boolean>>;
  uniqueId: string;
  triggerRef: React.RefObject<HTMLDivElement | null>;
  lastTriggerElementRef: React.RefObject<HTMLElement | null>;
  hasTitle: boolean;
  setHasTitle: React.Dispatch<React.SetStateAction<boolean>>;
  hasDescription: boolean;
  setHasDescription: React.Dispatch<React.SetStateAction<boolean>>;
};

const MorphingDialogContext =
  React.createContext<MorphingDialogContextType | null>(null);

function useMorphingDialog() {
  const context = useContext(MorphingDialogContext);
  if (!context) {
    throw new Error(
      'useMorphingDialog must be used within a MorphingDialogProvider'
    );
  }
  return context;
}

export type MorphingDialogProviderProps = {
  children: React.ReactNode;
  transition?: Transition;
};

function MorphingDialogProvider({
  children,
  transition,
}: MorphingDialogProviderProps) {
  const [isOpen, setIsOpen] = useState(false);
  const [hasTitle, setHasTitle] = useState(false);
  const [hasDescription, setHasDescription] = useState(false);
  const uniqueId = useId();
  const triggerRef = useRef<HTMLDivElement>(null);
  const lastTriggerElementRef = useRef<HTMLElement | null>(null);
  const wasOpenRef = useRef(false);

  // 弹窗从打开变为关闭时，在 Provider 侧恢复焦点（不受 Content 退出卸载影响）。
  useEffect(() => {
    if (isOpen) {
      wasOpenRef.current = true;
      return;
    }
    if (!wasOpenRef.current) return;
    wasOpenRef.current = false;

    const frame = window.requestAnimationFrame(() => {
      const target = triggerRef.current?.isConnected && triggerRef.current.tabIndex >= 0
        ? triggerRef.current
        : lastTriggerElementRef.current;
      if (target?.isConnected) {
        target.focus();
      }
    });

    return () => window.cancelAnimationFrame(frame);
  }, [isOpen]);

  const contextValue = useMemo(
    () => ({
      isOpen,
      setIsOpen,
      uniqueId,
      triggerRef,
      lastTriggerElementRef,
      hasTitle,
      setHasTitle,
      hasDescription,
      setHasDescription,
    }),
    [isOpen, uniqueId, hasTitle, hasDescription]
  );

  return (
    <MorphingDialogContext.Provider value={contextValue}>
      <MotionConfig transition={transition}>{children}</MotionConfig>
    </MorphingDialogContext.Provider>
  );
}

export type MorphingDialogProps = {
  children: React.ReactNode;
  transition?: Transition;
};

function MorphingDialog({ children, transition }: MorphingDialogProps) {
  return (
    <MorphingDialogProvider>
      <MotionConfig transition={transition}>{children}</MotionConfig>
    </MorphingDialogProvider>
  );
}

export type MorphingDialogTriggerProps = {
  children: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
  triggerRef?: React.RefObject<HTMLDivElement>;
  'aria-label'?: string;
  title?: string;
  onClick?: React.MouseEventHandler<HTMLDivElement>;
  onKeyDown?: React.KeyboardEventHandler<HTMLDivElement>;
};

function MorphingDialogTrigger({
  children,
  className,
  style,
  triggerRef: triggerRefProp,
  'aria-label': ariaLabel,
  title,
  onClick: onClickProp,
  onKeyDown: onKeyDownProp,
}: MorphingDialogTriggerProps) {
  const { setIsOpen, isOpen, uniqueId, triggerRef, lastTriggerElementRef } = useMorphingDialog();

  const handleClick = useCallback(
    (event: React.MouseEvent<HTMLDivElement>) => {
      onClickProp?.(event);
      if (event.defaultPrevented) return;
      if (!isOpen) {
        lastTriggerElementRef.current = event.currentTarget;
      }
      setIsOpen(!isOpen);
    },
    [isOpen, lastTriggerElementRef, onClickProp, setIsOpen]
  );

  const handleKeyDown = useCallback(
    (event: React.KeyboardEvent<HTMLDivElement>) => {
      onKeyDownProp?.(event);
      if (event.defaultPrevented) return;
      if (event.target !== event.currentTarget) return;
      if (event.key === 'Enter' || event.key === ' ') {
        event.preventDefault();
        if (!isOpen) {
          lastTriggerElementRef.current = event.currentTarget;
        }
        setIsOpen(!isOpen);
      }
    },
    [isOpen, lastTriggerElementRef, onKeyDownProp, setIsOpen]
  );

  // Important: when dialog is open, framer-motion shared-layout can temporarily
  // "flash" the trigger back into its original position during internal re-layouts.
  // To make this robust, we render a non-motion placeholder (still in layout flow)
  // instead of the motion trigger while open.
  if (isOpen) {
    return (
      <div
        ref={triggerRefProp ?? triggerRef}
        className={cn('relative', className)}
        style={{ ...style, visibility: 'hidden', pointerEvents: 'none' }}
        aria-hidden
      >
        {children}
      </div>
    );
  }

  return (
    <motion.div
      ref={triggerRefProp ?? triggerRef}
      layoutId={`dialog-${uniqueId}`}
      className={cn('relative cursor-pointer', className)}
      onClick={handleClick}
      onKeyDown={handleKeyDown}
      style={style}
      title={title}
      aria-haspopup='dialog'
      aria-expanded={isOpen}
      aria-controls={`motion-ui-morphing-dialog-content-${uniqueId}`}
      aria-label={ariaLabel}
      role='button'
      tabIndex={0}
    >
      {children}
    </motion.div>
  );
}

export type MorphingDialogContentProps = {
  children: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
  dismissOnClickOutside?: boolean;
  'aria-label'?: string;
};

function MorphingDialogContent({
  children,
  className,
  style,
  dismissOnClickOutside = true,
  'aria-label': ariaLabel,
}: MorphingDialogContentProps) {
  const {
    setIsOpen,
    isOpen,
    uniqueId,
    lastTriggerElementRef,
    hasTitle,
    hasDescription,
  } = useMorphingDialog();
  const containerRef = useRef<HTMLDivElement>(null);

  // 打开时注册到顶层栈并锁定滚动；关闭开始或卸载时立刻注销，退出动画期间不再抢占 Esc/焦点。
  useEffect(() => {
    if (!isOpen) return;

    const activeElement = document.activeElement as HTMLElement | null;
    if (activeElement && !containerRef.current?.contains(activeElement)) {
      lastTriggerElementRef.current = activeElement;
    }

    registerOpenDialog(uniqueId);

    if (!containerRef.current?.contains(document.activeElement)) {
      const focusable = getFocusableElements(containerRef.current);
      if (focusable.length > 0) {
        focusable[0]?.focus();
      } else {
        containerRef.current?.focus();
      }
    }

    const handleKeyDown = (event: KeyboardEvent) => {
      if (!isTopDialog(uniqueId)) return;

      if (event.key === 'Escape') {
        if (event.defaultPrevented) return;
        if (hasBlockingOverlayAbove(containerRef.current)) return;
        event.preventDefault();
        setIsOpen(false);
        return;
      }

      if (event.key === 'Tab') {
        const currentActive = document.activeElement as HTMLElement | null;
        const activeOverlay = currentActive?.closest<HTMLElement>(
          '[data-slot="select-content"], [data-slot="popover-content"]'
        );
        if (activeOverlay) {
          const overlayElements = getFocusableElements(activeOverlay);
          if (overlayElements.length === 0) {
            event.preventDefault();
            return;
          }
          const overlayFirst = overlayElements[0]!;
          const overlayLast = overlayElements[overlayElements.length - 1]!;
          if (event.shiftKey && currentActive === overlayFirst) {
            event.preventDefault();
            overlayLast.focus();
          } else if (!event.shiftKey && currentActive === overlayLast) {
            event.preventDefault();
            overlayFirst.focus();
          }
          return;
        }

        const elements = getFocusableElements(containerRef.current);
        if (elements.length === 0) {
          event.preventDefault();
          containerRef.current?.focus();
          return;
        }

        const first = elements[0]!;
        const last = elements[elements.length - 1]!;
        const inside = currentActive ? containerRef.current?.contains(currentActive) : false;

        if (!inside) {
          event.preventDefault();
          (event.shiftKey ? last : first).focus();
          return;
        }

        if (event.shiftKey && currentActive === first) {
          event.preventDefault();
          last.focus();
        } else if (!event.shiftKey && currentActive === last) {
          event.preventDefault();
          first.focus();
        }
      }
    };

    document.addEventListener('keydown', handleKeyDown);

    return () => {
      document.removeEventListener('keydown', handleKeyDown);
      unregisterOpenDialog(uniqueId);
    };
  }, [isOpen, lastTriggerElementRef, setIsOpen, uniqueId]);

  useClickOutside(
    containerRef,
    () => {
      if (isOpen && dismissOnClickOutside && isTopDialog(uniqueId)) {
        setIsOpen(false);
      }
    },
    (event) => {
      if (!isTopDialog(uniqueId)) {
        return true;
      }
      const target = event.target as HTMLElement | null;
      if (target?.closest('[data-slot="select-content"], [data-slot="popover-content"]')) {
        return true;
      }
      const otherDialog = target?.closest<HTMLElement>('[data-slot="morphing-dialog-content"]');
      if (otherDialog && otherDialog !== containerRef.current) {
        return true;
      }
      if (hasBlockingOverlayAbove(containerRef.current)) {
        return true;
      }
      return false;
    }
  );

  return (
    <motion.div
      ref={containerRef}
      id={`motion-ui-morphing-dialog-content-${uniqueId}`}
      data-slot="morphing-dialog-content"
      layoutId={`dialog-${uniqueId}`}
      className={cn('overflow-hidden outline-none', className)}
      style={style}
      role='dialog'
      aria-modal='true'
      tabIndex={-1}
      aria-label={!hasTitle ? ariaLabel : undefined}
      aria-labelledby={hasTitle ? `motion-ui-morphing-dialog-title-${uniqueId}` : undefined}
      aria-describedby={hasDescription ? `motion-ui-morphing-dialog-description-${uniqueId}` : undefined}
    >
      {children}
    </motion.div>
  );
}

export type MorphingDialogContainerProps = {
  children: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
};

function MorphingDialogContainer({ children, className, style }: MorphingDialogContainerProps) {
  const { isOpen, uniqueId } = useMorphingDialog();
  const [mounted, setMounted] = useState(false);

  useEffect(() => {
    // Schedule state update for next tick to avoid synchronous update warning
    const timer = setTimeout(() => setMounted(true), 0);
    return () => {
      clearTimeout(timer);
      setMounted(false);
    };
  }, []);

  if (!mounted) return null;

  return createPortal(
    <AnimatePresence initial={false} mode='sync'>
      {isOpen && (
        <>
          <motion.div
            key={`backdrop-${uniqueId}`}
            className='fixed inset-0 h-full w-full bg-white/40 backdrop-blur-xs dark:bg-black/40 z-50'
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
          />
          <div
            className={cn('fixed inset-0 z-50 flex items-center justify-center', className)}
            style={style}
          >
            {children}
          </div>
        </>
      )}
    </AnimatePresence>,
    document.body
  );
}

export type MorphingDialogTitleProps = {
  children: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
};

function MorphingDialogTitle({
  children,
  className,
  style,
}: MorphingDialogTitleProps) {
  const { uniqueId, setHasTitle } = useMorphingDialog();

  useEffect(() => {
    setHasTitle(true);
    return () => setHasTitle(false);
  }, [setHasTitle]);

  return (
    <motion.div
      id={`motion-ui-morphing-dialog-title-${uniqueId}`}
      layoutId={`dialog-title-container-${uniqueId}`}
      className={className}
      style={style}
      layout
    >
      {children}
    </motion.div>
  );
}

export type MorphingDialogSubtitleProps = {
  children: React.ReactNode;
  className?: string;
  style?: React.CSSProperties;
};

function MorphingDialogSubtitle({
  children,
  className,
  style,
}: MorphingDialogSubtitleProps) {
  const { uniqueId } = useMorphingDialog();

  return (
    <motion.div
      layoutId={`dialog-subtitle-container-${uniqueId}`}
      className={className}
      style={style}
    >
      {children}
    </motion.div>
  );
}

export type MorphingDialogDescriptionProps = {
  children: React.ReactNode;
  className?: string;
  disableLayoutAnimation?: boolean;
  variants?: {
    initial: Variant;
    animate: Variant;
    exit: Variant;
  };
};

function MorphingDialogDescription({
  children,
  className,
  variants,
  disableLayoutAnimation,
}: MorphingDialogDescriptionProps) {
  const { uniqueId, setHasDescription } = useMorphingDialog();

  useEffect(() => {
    setHasDescription(true);
    return () => setHasDescription(false);
  }, [setHasDescription]);

  return (
    <motion.div
      key={`dialog-description-${uniqueId}`}
      layoutId={
        disableLayoutAnimation
          ? undefined
          : `dialog-description-content-${uniqueId}`
      }
      variants={variants}
      className={className}
      initial='initial'
      animate='animate'
      exit='exit'
      id={`motion-ui-morphing-dialog-description-${uniqueId}`}
    >
      {children}
    </motion.div>
  );
}

export type MorphingDialogImageProps = {
  src: string;
  alt: string;
  className?: string;
  style?: React.CSSProperties;
};

function MorphingDialogImage({
  src,
  alt,
  className,
  style,
}: MorphingDialogImageProps) {
  const { uniqueId } = useMorphingDialog();

  return (
    <motion.img
      src={src}
      alt={alt}
      className={cn(className)}
      layoutId={`dialog-img-${uniqueId}`}
      style={style}
    />
  );
}

export type MorphingDialogCloseProps = {
  children?: React.ReactNode;
  className?: string;
  'aria-label'?: string;
  variants?: {
    initial: Variant;
    animate: Variant;
    exit: Variant;
  };
};

function MorphingDialogClose({
  children,
  className,
  'aria-label': ariaLabel = 'Close dialog',
  variants,
}: MorphingDialogCloseProps) {
  const { setIsOpen, uniqueId } = useMorphingDialog();

  const handleClose = useCallback(() => {
    setIsOpen(false);
  }, [setIsOpen]);

  return (
    <motion.button
      onClick={handleClose}
      type='button'
      aria-label={ariaLabel}
      key={`dialog-close-${uniqueId}`}
      className={cn('absolute top-6 right-6', className)}
      initial='initial'
      animate='animate'
      exit='exit'
      variants={variants}
    >
      {children || <XIcon size={24} />}
    </motion.button>
  );
}

export {
  MorphingDialog,
  MorphingDialogTrigger,
  MorphingDialogContainer,
  MorphingDialogContent,
  MorphingDialogClose,
  MorphingDialogTitle,
  MorphingDialogSubtitle,
  MorphingDialogDescription,
  MorphingDialogImage,
  useMorphingDialog,
};
