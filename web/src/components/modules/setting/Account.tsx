import { useState } from 'react';
import { useTranslations } from 'use-intl';
import { User, KeyRound, Lock, Eye, EyeOff, Pencil, Check, X, Loader } from 'lucide-react';
import { Input } from '@/components/ui/input';
import {
    MorphingDialog,
    MorphingDialogContainer,
    MorphingDialogContent,
    MorphingDialogTitle,
    MorphingDialogTrigger,
    useMorphingDialog,
} from '@/components/ui/morphing-dialog';
import { useChangeUsername, useChangePassword, useAuth } from '@/api/user';
import { toast } from 'sonner';

/** 密码输入框，附带显示/隐藏切换 */
function PasswordInput({
    value,
    onChange,
    placeholder,
    disabled,
}: {
    value: string;
    onChange: (value: string) => void;
    placeholder: string;
    disabled: boolean;
}) {
    const tLogin = useTranslations('login');
    const [visible, setVisible] = useState(false);

    return (
        <div className="relative">
            <Input
                type={visible ? 'text' : 'password'}
                value={value}
                onChange={(e) => onChange(e.target.value)}
                placeholder={placeholder}
                className="h-9 text-sm rounded-xl pr-10"
                disabled={disabled}
            />
            <button
                type="button"
                disabled={disabled}
                onClick={() => setVisible(!visible)}
                aria-label={visible ? tLogin('passwordHide') : tLogin('passwordShow')}
                title={visible ? tLogin('passwordHide') : tLogin('passwordShow')}
                className="absolute right-2 top-1/2 flex size-7 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-50"
            >
                {visible ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
            </button>
        </div>
    );
}

/** 修改用户名的弹窗表单，成功后延迟登出 */
function UsernameDialogBody() {
    const t = useTranslations('setting');
    const { setIsOpen } = useMorphingDialog();
    const { logout } = useAuth();
    const changeUsername = useChangeUsername();
    const [newUsername, setNewUsername] = useState('');

    const handleSubmit = (e: React.FormEvent) => {
        e.preventDefault();
        if (!newUsername.trim()) {
            toast.error(t('account.username.empty'));
            return;
        }

        changeUsername.mutate(
            { newUsername: newUsername.trim() },
            {
                onSuccess: () => {
                    toast.success(t('account.username.success'));
                    setIsOpen(false);
                    setTimeout(() => logout(), 1000);
                },
                onError: () => toast.error(t('account.username.failed')),
            }
        );
    };

    return (
        <form onSubmit={handleSubmit} className="grid gap-3">
            <MorphingDialogTitle className="text-base font-semibold text-card-foreground">
                {t('account.username.label')}
            </MorphingDialogTitle>

            <Input
                autoFocus
                type="text"
                value={newUsername}
                onChange={(e) => setNewUsername(e.target.value)}
                placeholder={t('account.username.placeholder')}
                className="h-9 text-sm rounded-xl"
                disabled={changeUsername.isPending}
            />

            <div className="flex gap-2 pt-1">
                <button
                    type="button"
                    onClick={() => setIsOpen(false)}
                    disabled={changeUsername.isPending}
                    className="flex-1 h-9 flex items-center justify-center gap-1.5 rounded-xl bg-muted text-muted-foreground text-sm font-medium transition-all hover:bg-muted/80 active:scale-[0.98] disabled:opacity-50"
                >
                    <X className="size-4" />
                    {t('account.cancel')}
                </button>
                <button
                    type="submit"
                    disabled={changeUsername.isPending || !newUsername.trim()}
                    className="flex-1 h-9 flex items-center justify-center gap-1.5 rounded-xl bg-primary text-primary-foreground text-sm font-medium transition-all hover:bg-primary/90 active:scale-[0.98] disabled:opacity-50"
                >
                    {changeUsername.isPending ? <Loader className="size-4 animate-spin" /> : <Check className="size-4" />}
                    {changeUsername.isPending ? t('account.saving') : t('account.save')}
                </button>
            </div>
        </form>
    );
}

/** 修改密码的弹窗表单，成功后延迟登出 */
function PasswordDialogBody() {
    const t = useTranslations('setting');
    const { setIsOpen } = useMorphingDialog();
    const { logout } = useAuth();
    const changePassword = useChangePassword();
    const [oldPassword, setOldPassword] = useState('');
    const [newPassword, setNewPassword] = useState('');
    const [confirmPassword, setConfirmPassword] = useState('');

    const handleSubmit = (e: React.FormEvent) => {
        e.preventDefault();
        if (!oldPassword) {
            toast.error(t('account.password.oldEmpty'));
            return;
        }
        if (!newPassword) {
            toast.error(t('account.password.newEmpty'));
            return;
        }
        if (newPassword !== confirmPassword) {
            toast.error(t('account.password.mismatch'));
            return;
        }
        if (newPassword.length < 6) {
            toast.error(t('account.password.tooShort'));
            return;
        }

        changePassword.mutate(
            { oldPassword, newPassword },
            {
                onSuccess: () => {
                    toast.success(t('account.password.success'));
                    setIsOpen(false);
                    setTimeout(() => logout(), 1000);
                },
                onError: () => toast.error(t('account.password.failed')),
            }
        );
    };

    return (
        <form onSubmit={handleSubmit} className="grid gap-3">
            <MorphingDialogTitle className="text-base font-semibold text-card-foreground">
                {t('account.password.label')}
            </MorphingDialogTitle>

            <div className="grid gap-2">
                <PasswordInput
                    value={oldPassword}
                    onChange={setOldPassword}
                    placeholder={t('account.password.oldPlaceholder')}
                    disabled={changePassword.isPending}
                />
                <PasswordInput
                    value={newPassword}
                    onChange={setNewPassword}
                    placeholder={t('account.password.newPlaceholder')}
                    disabled={changePassword.isPending}
                />
                <PasswordInput
                    value={confirmPassword}
                    onChange={setConfirmPassword}
                    placeholder={t('account.password.confirmPlaceholder')}
                    disabled={changePassword.isPending}
                />
            </div>

            <div className="flex gap-2 pt-1">
                <button
                    type="button"
                    onClick={() => setIsOpen(false)}
                    disabled={changePassword.isPending}
                    className="flex-1 h-9 flex items-center justify-center gap-1.5 rounded-xl bg-muted text-muted-foreground text-sm font-medium transition-all hover:bg-muted/80 active:scale-[0.98] disabled:opacity-50"
                >
                    <X className="size-4" />
                    {t('account.cancel')}
                </button>
                <button
                    type="submit"
                    disabled={changePassword.isPending || !oldPassword || !newPassword || !confirmPassword}
                    className="flex-1 h-9 flex items-center justify-center gap-1.5 rounded-xl bg-primary text-primary-foreground text-sm font-medium transition-all hover:bg-primary/90 active:scale-[0.98] disabled:opacity-50"
                >
                    {changePassword.isPending ? <Loader className="size-4 animate-spin" /> : <Check className="size-4" />}
                    {changePassword.isPending ? t('account.saving') : t('account.password.change')}
                </button>
            </div>
        </form>
    );
}

export function SettingAccount() {
    const t = useTranslations('setting');

    return (
        <div className="rounded-3xl border border-border bg-card p-6 space-y-5">
            <h2 className="text-lg font-bold text-card-foreground flex items-center gap-2">
                <User className="h-5 w-5 shrink-0" />
                {t('account.title')}
            </h2>

            {/* 修改用户名 */}
            <div className="flex items-center justify-between gap-4">
                <div className="flex items-center gap-3 min-w-0">
                    <KeyRound className="h-5 w-5 shrink-0 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('account.username.label')}</span>
                </div>
                <MorphingDialog>
                    <MorphingDialogTrigger
                        aria-label={t('account.username.label')}
                        title={t('account.username.label')}
                        className="flex size-8 items-center justify-center rounded-lg bg-muted/60 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground active:scale-95"
                    >
                        <Pencil className="size-4" />
                    </MorphingDialogTrigger>
                    <MorphingDialogContainer>
                        <MorphingDialogContent
                            dismissOnClickOutside={false}
                            className="w-[min(420px,calc(100vw-2rem))] rounded-3xl border border-border bg-card p-5 text-card-foreground shadow-xl"
                        >
                            <UsernameDialogBody />
                        </MorphingDialogContent>
                    </MorphingDialogContainer>
                </MorphingDialog>
            </div>

            {/* 修改密码 */}
            <div className="flex items-center justify-between gap-4">
                <div className="flex items-center gap-3 min-w-0">
                    <Lock className="h-5 w-5 shrink-0 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('account.password.label')}</span>
                </div>
                <MorphingDialog>
                    <MorphingDialogTrigger
                        aria-label={t('account.password.label')}
                        title={t('account.password.label')}
                        className="flex size-8 items-center justify-center rounded-lg bg-muted/60 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground active:scale-95"
                    >
                        <Pencil className="size-4" />
                    </MorphingDialogTrigger>
                    <MorphingDialogContainer>
                        <MorphingDialogContent
                            dismissOnClickOutside={false}
                            className="w-[min(420px,calc(100vw-2rem))] rounded-3xl border border-border bg-card p-5 text-card-foreground shadow-xl"
                        >
                            <PasswordDialogBody />
                        </MorphingDialogContent>
                    </MorphingDialogContainer>
                </MorphingDialog>
            </div>
        </div>
    );
}
