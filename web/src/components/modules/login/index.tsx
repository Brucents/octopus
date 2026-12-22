import { useState } from "react"
import type React from "react"
import { useTranslations } from 'use-intl'
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"
import { useLogin } from "@/api/user"
import { useAPIKeyLogin } from "@/api/apikey"
import { ApiError } from "@/api/client"
import { cn } from "@/lib/utils"
import { useTheme } from "@/provider/theme"
import { useSettingStore, type Locale } from "@/stores/setting"
import Logo from "@/components/modules/logo"
import { Eye, EyeOff, HelpCircle, KeyRound, LoaderCircle, Monitor, Moon, Sun, User } from "lucide-react"
import {
  Tabs,
  TabsList,
  TabsTrigger,
  TabsContent,
} from "@/components/ui/tabs"

type LoginMode = 'user' | 'apikey';

interface SecretInputProps {
  id: string
  name: string
  value: string
  placeholder: string
  disabled: boolean
  autoComplete: string
  invalid: boolean
  describedBy?: string
  onChange: (value: string) => void
  showLabel: string
  hideLabel: string
  detectCapsLock?: boolean
  capsLockLabel?: string
}

// SecretInput 渲染可切换明文的敏感输入框，并在需要时提示大写锁定状态。
function SecretInput({
  id,
  name,
  value,
  placeholder,
  disabled,
  autoComplete,
  invalid,
  describedBy,
  onChange,
  showLabel,
  hideLabel,
  detectCapsLock = false,
  capsLockLabel,
}: SecretInputProps) {
  const [visible, setVisible] = useState(false)
  const [capsLock, setCapsLock] = useState(false)

  const handleCapsLock = (e: React.KeyboardEvent<HTMLInputElement>) => {
    setCapsLock(e.getModifierState('CapsLock'))
  }

  return (
    <div className="space-y-2">
      <div className="relative">
        <Input
          id={id}
          name={name}
          type={visible ? 'text' : 'password'}
          placeholder={placeholder}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          required
          disabled={disabled}
          autoComplete={autoComplete}
          autoCapitalize="none"
          spellCheck={false}
          aria-invalid={invalid || undefined}
          aria-describedby={describedBy}
          onKeyDown={detectCapsLock ? handleCapsLock : undefined}
          onKeyUp={detectCapsLock ? handleCapsLock : undefined}
          onBlur={detectCapsLock ? () => setCapsLock(false) : undefined}
          className="pr-10"
        />
        <button
          type="button"
          onClick={() => setVisible((prev) => !prev)}
          disabled={disabled}
          aria-label={visible ? hideLabel : showLabel}
          title={visible ? hideLabel : showLabel}
          className="absolute right-1 top-1/2 flex size-7 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-50"
        >
          {visible ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
        </button>
      </div>
      {detectCapsLock && capsLock && (
        <FieldDescription aria-live="polite" className="text-xs">{capsLockLabel}</FieldDescription>
      )}
    </div>
  )
}

// LoginForm 渲染用户密码和 API Key 两种登录表单。
export function LoginForm() {
  const t = useTranslations('login')
  const tSetting = useTranslations('setting')
  const { theme, setTheme } = useTheme()
  const { locale, setLocale } = useSettingStore()
  const [mode, setMode] = useState<LoginMode>('user')
  const [username, setUsername] = useState("")
  const [password, setPassword] = useState("")
  const [trustDevice, setTrustDevice] = useState(false) // trustDevice 表示是否请求后端签发 30 天登录凭证。
  const [apiKey, setApiKey] = useState("")
  const [error, setError] = useState<string | null>(null)

  const loginMutation = useLogin()
  const apiKeyLoginMutation = useAPIKeyLogin()

  const errorId = 'login-error'
  const hasError = error !== null

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setError(null)

    const trimmedUsername = username.trim()
    const trimmedApiKey = apiKey.trim()

    if (mode === 'user' && (!trimmedUsername || !password)) {
      setError(t('error.required'))
      return
    }
    if (mode === 'apikey' && !trimmedApiKey) {
      setError(t('error.apikeyRequired'))
      return
    }

    try {
      if (mode === 'user') {
        await loginMutation.mutateAsync({
          username: trimmedUsername,
          password,
          expire: trustDevice ? -1 : 86400,
        })
      } else {
        await apiKeyLoginMutation.mutateAsync(trimmedApiKey)
      }
    } catch (err: unknown) {
      if (err instanceof ApiError) {
        if (mode === 'apikey') {
          const message = err.message.toLowerCase()
          if (message.includes('disabled')) {
            setError(t('error.apikeyDisabled'))
          } else if (message.includes('expired')) {
            setError(t('error.apikeyExpired'))
          } else if (message.includes('max cost')) {
            setError(t('error.apikeyMaxCost'))
          } else if (err.status === 401) {
            setError(t('error.apikeyInvalid'))
          } else {
            setError(t('error.generic'))
          }
        } else if (err.status === 401) {
          setError(t('error.invalidCredentials'))
        } else {
          setError(t('error.generic'))
        }
      } else {
        setError(t('error.network'))
      }
    }
  }

  const isPending = loginMutation.isPending || apiKeyLoginMutation.isPending

  const handleModeChange = (value: string) => {
    setMode(value as LoginMode)
    setError(null)
  }

  const handleUsernameChange = (value: string) => {
    setUsername(value)
    setError(null)
  }

  const handlePasswordChange = (value: string) => {
    setPassword(value)
    setError(null)
  }

  const handleApiKeyChange = (value: string) => {
    setApiKey(value)
    setError(null)
  }

  return (
    <div className="relative flex min-h-dvh animate-in items-center justify-center px-6 py-20 text-foreground fade-in duration-300 motion-reduce:animate-none">
      <div className="absolute right-4 top-4 flex items-center gap-2 sm:right-6 sm:top-6">
        <Select value={theme} onValueChange={setTheme}>
          <SelectTrigger
            size="sm"
            className="w-auto rounded-xl bg-background/70"
            aria-label={tSetting('theme.label')}
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent className="rounded-xl">
            <SelectItem value="light" className="rounded-xl">
              <Sun className="size-4" />
              {tSetting('theme.light')}
            </SelectItem>
            <SelectItem value="dark" className="rounded-xl">
              <Moon className="size-4" />
              {tSetting('theme.dark')}
            </SelectItem>
            <SelectItem value="system" className="rounded-xl">
              <Monitor className="size-4" />
              {tSetting('theme.system')}
            </SelectItem>
          </SelectContent>
        </Select>
        <Select value={locale} onValueChange={(value) => setLocale(value as Locale)}>
          <SelectTrigger
            size="sm"
            className="w-auto rounded-xl bg-background/70"
            aria-label={tSetting('language.label')}
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent className="rounded-xl">
            <SelectItem value="zh_hans" className="rounded-xl">{tSetting('language.zh_hans')}</SelectItem>
            <SelectItem value="zh_hant" className="rounded-xl">{tSetting('language.zh_hant')}</SelectItem>
            <SelectItem value="en" className="rounded-xl">{tSetting('language.en')}</SelectItem>
          </SelectContent>
        </Select>
      </div>

      <div className="w-full max-w-sm space-y-8">
        <header className="flex flex-col items-center gap-3">
          <Logo size={48} />
          <h1 className="text-2xl font-bold">Octopus</h1>
        </header>

        <Tabs value={mode} onValueChange={handleModeChange}>
          <TabsList className="flex h-auto w-full rounded-2xl bg-muted p-1 group-data-[orientation=horizontal]/tabs:h-auto">
            <TabsTrigger
              value="user"
              disabled={isPending}
              className="h-auto w-full flex items-center justify-center gap-2 py-2.5 px-4 rounded-xl text-sm font-medium transition-colors data-[state=active]:text-foreground data-[state=inactive]:text-muted-foreground data-[state=inactive]:hover:text-foreground"
            >
              <User className="w-4 h-4" />
              {t('mode.user')}
            </TabsTrigger>
            <TabsTrigger
              value="apikey"
              disabled={isPending}
              className="h-auto w-full flex items-center justify-center gap-2 py-2.5 px-4 rounded-xl text-sm font-medium transition-colors data-[state=active]:text-foreground data-[state=inactive]:text-muted-foreground data-[state=inactive]:hover:text-foreground"
            >
              <KeyRound className="w-4 h-4" />
              {t('mode.apikey')}
            </TabsTrigger>
          </TabsList>

          <form onSubmit={handleSubmit} noValidate className="space-y-6 pt-2">
            <div className="py-4">
              <TabsContent value="user" className="space-y-6">
                <Field>
                  <FieldLabel htmlFor="username">{t('username')}</FieldLabel>
                  <Input
                    id="username"
                    name="username"
                    type="text"
                    placeholder={t('usernamePlaceholder')}
                    value={username}
                    onChange={(e) => handleUsernameChange(e.target.value)}
                    required
                    disabled={isPending}
                    autoFocus
                    autoComplete="username"
                    autoCapitalize="none"
                    spellCheck={false}
                    aria-invalid={hasError || undefined}
                    aria-describedby={hasError ? errorId : undefined}
                  />
                </Field>
                <Field>
                  <FieldLabel htmlFor="password">{t('password')}</FieldLabel>
                  <SecretInput
                    id="password"
                    name="password"
                    value={password}
                    placeholder={t('passwordPlaceholder')}
                    disabled={isPending}
                    autoComplete="current-password"
                    invalid={hasError}
                    describedBy={hasError ? errorId : undefined}
                    onChange={handlePasswordChange}
                    showLabel={t('passwordShow')}
                    hideLabel={t('passwordHide')}
                    detectCapsLock
                    capsLockLabel={t('capsLock')}
                  />
                </Field>
                <Field orientation="horizontal" data-disabled={isPending} className="items-center gap-2.5">
                  <Checkbox
                    id="trust-device"
                    checked={trustDevice}
                    onCheckedChange={(checked) => setTrustDevice(checked === true)}
                    disabled={isPending}
                  />
                  <div className="flex items-center gap-1.5">
                    <FieldLabel
                      htmlFor="trust-device"
                      className={cn(
                        "cursor-pointer font-normal transition-colors",
                        trustDevice ? "text-foreground" : "text-muted-foreground hover:text-foreground"
                      )}
                    >
                      {t('trustDevice')}
                    </FieldLabel>
                    <Popover>
                      <PopoverTrigger asChild>
                        <button
                          type="button"
                          disabled={isPending}
                          aria-label={t('trustDeviceHelp')}
                          className="-ml-0.5 inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground/75 transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-50"
                        >
                          <HelpCircle className="size-3.5" />
                        </button>
                      </PopoverTrigger>
                      <PopoverContent
                        side="top"
                        align="center"
                        sideOffset={6}
                        className="w-64 rounded-xl p-3 text-xs leading-relaxed text-popover-foreground"
                      >
                        {t('trustDeviceHelp')}
                      </PopoverContent>
                    </Popover>
                  </div>
                </Field>
              </TabsContent>
              <TabsContent value="apikey">
                <Field>
                  <FieldLabel htmlFor="apikey">{t('apikey')}</FieldLabel>
                  <SecretInput
                    id="apikey"
                    name="apikey"
                    value={apiKey}
                    placeholder={t('apikeyPlaceholder')}
                    disabled={isPending}
                    autoComplete="off"
                    invalid={hasError}
                    describedBy={hasError ? errorId : undefined}
                    onChange={handleApiKeyChange}
                    showLabel={t('apikeyShow')}
                    hideLabel={t('apikeyHide')}
                  />
                  <FieldDescription className="text-xs leading-relaxed">{t('apikeyHelp')}</FieldDescription>
                </Field>
              </TabsContent>
            </div>

            {error && <FieldError id={errorId}>{error}</FieldError>}

            <Button type="submit" disabled={isPending} className="w-full">
              {isPending ? (
                <>
                  <LoaderCircle className="size-4 animate-spin" />
                  {t('button.loading')}
                </>
              ) : (
                t('button.submit')
              )}
            </Button>
          </form>
        </Tabs>
      </div>
    </div>
  )
}
