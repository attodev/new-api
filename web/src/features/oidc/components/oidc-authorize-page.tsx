/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
// fork: O13 — OIDC authorization endpoint page (/oauth2/authorize).
import { useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Loader2 } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { logout } from '@/features/auth/api'
import { AuthLayout } from '@/features/auth/auth-layout'
import {
  clearAuthenticatedClientState,
  clearAuthentication,
  refreshAuthentication,
  resolveAuthentication,
} from '@/lib/auth-session'
import { getServerMessage } from '@/lib/server-error-message'

import { authorizeOidc, readAuthorizeParams } from '../api'
import { replaceLocation } from '../lib/location'

type Phase =
  | { kind: 'working' }
  | { kind: 'email_required'; message?: string }
  | { kind: 'invalid'; message?: string }
  | {
      kind: 'confirm'
      username: string
      deviceName: string
      cancelUrl: string
    }

/**
 * OIDC authorization endpoint, rendered as a page: Open WebUI sends the
 * browser here, and only the SPA holds the dashboard session (an in-memory
 * Bearer token restored from the refresh cookie). The page restores that
 * session, then calls the same-origin authorize API and acts on the answer:
 * no session -> sign in and come back to this exact URL; success or a
 * redirectable OAuth error -> follow the server's redirect; any other error
 * -> explain it here and never trust redirect_uri.
 */
export function OidcAuthorizePage() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [phase, setPhase] = useState<Phase>({ kind: 'working' })
  const [submitting, setSubmitting] = useState(false)
  const started = useRef(false)

  const toSignIn = useCallback(() => {
    void navigate({
      to: '/sign-in',
      search: { redirect: window.location.pathname + window.location.search },
      replace: true,
    })
  }, [navigate])

  // One authorize POST (retried once after a token refresh) and what to do
  // with its answer. `confirmed` is the native client's "Allow" click.
  const authorize = useCallback(
    async (confirmed: boolean) => {
      // Read the raw query: the router JSON-parses search values, which
      // could turn number-like state/nonce values into numbers.
      const params = readAuthorizeParams(window.location.search)
      let { status, body } = await (confirmed
        ? authorizeOidc(params, true)
        : authorizeOidc(params))
      if (status === 401) {
        // The access token may have expired since it was checked. Refresh it
        // from the refresh cookie and try once more before asking for a
        // password.
        const refreshed = await refreshAuthentication()
        if (refreshed.kind === 'transient_error') {
          setPhase({ kind: 'invalid', message: t('Request failed') })
          return
        }
        if (refreshed.kind === 'authenticated') {
          ;({ status, body } = await (confirmed
            ? authorizeOidc(params, true)
            : authorizeOidc(params)))
        }
      }
      if (status === 401) {
        // The server refused this session (revoked, disabled user) or it could
        // not be refreshed. Drop it so sign-in asks for credentials instead of
        // bouncing back here.
        clearAuthentication(false)
        toSignIn()
        return
      }

      const redirectUrl = body?.data?.redirect_url
      if (redirectUrl) {
        replaceLocation(redirectUrl)
        return
      }
      if (!confirmed && body?.data?.needs_confirmation) {
        setPhase({
          kind: 'confirm',
          username: body.data.username ?? '',
          deviceName: body.data.device_name ?? '',
          cancelUrl: body.data.cancel_url ?? '',
        })
        return
      }
      // No body: the request itself failed (network, proxy), not the OAuth check.
      const message = body ? getServerMessage(body) : t('Request failed')
      setPhase(
        body?.error === 'email_required'
          ? { kind: 'email_required', message }
          : { kind: 'invalid', message }
      )
    },
    [t, toSignIn]
  )

  useEffect(() => {
    // One authorization code per visit, also under StrictMode's double effect.
    if (started.current) return
    started.current = true

    void (async () => {
      const outcome = await resolveAuthentication()
      if (outcome.kind === 'transient_error') {
        setPhase({ kind: 'invalid', message: t('Request failed') })
        return
      }
      if (outcome.kind !== 'authenticated') {
        toSignIn()
        return
      }
      await authorize(false)
    })()
  }, [authorize, t, toSignIn])

  const allow = async () => {
    setSubmitting(true)
    try {
      await authorize(true)
    } finally {
      setSubmitting(false)
    }
  }

  // Same sequence as the user menu's Sign out: end the server session, drop
  // the client state, then come back here after signing in as someone else.
  const switchAccount = async () => {
    setSubmitting(true)
    try {
      const response = await logout()
      if (!response.success) {
        toast.error(t('Failed to sign out session'))
        return
      }
      clearAuthenticatedClientState(queryClient)
      toSignIn()
    } catch {
      toast.error(t('Failed to sign out session'))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <AuthLayout>
      <div className='mx-auto flex w-full max-w-sm flex-col items-center gap-4 text-center'>
        {phase.kind === 'working' && (
          <>
            <Loader2 className='text-muted-foreground size-6 animate-spin' />
            <p className='text-muted-foreground text-sm'>
              {t('Signing you in to the external app...')}
            </p>
          </>
        )}
        {phase.kind === 'confirm' && (
          <>
            <p className='text-sm'>
              {phase.deviceName
                ? t(
                    'The AionUi client ({{device}}) is requesting an API token for your account.',
                    { device: phase.deviceName }
                  )
                : t(
                    'The AionUi client is requesting an API token for your account.'
                  )}
            </p>
            <p className='text-muted-foreground text-sm'>
              {t('Account: {{username}}', { username: phase.username })}
            </p>
            <p className='text-sm'>
              {t(
                'Only allow this if you just started signing in from the AionUi app on this computer. It grants full API access to your account.'
              )}
            </p>
            <div className='flex flex-wrap justify-center gap-2'>
              <Button onClick={() => void allow()} disabled={submitting}>
                {submitting && <Loader2 className='size-4 animate-spin' />}
                {t('Allow')}
              </Button>
              <Button
                variant='outline'
                onClick={() => replaceLocation(phase.cancelUrl)}
                disabled={submitting}
              >
                {t('Cancel')}
              </Button>
            </div>
            <Button
              variant='link'
              onClick={() => void switchAccount()}
              disabled={submitting}
            >
              {t('Sign in with a different account')}
            </Button>
          </>
        )}
        {phase.kind === 'email_required' && (
          <>
            <h2 className='text-lg font-semibold'>
              {t('Email address required')}
            </h2>
            <p className='text-muted-foreground text-sm'>
              {phase.message ||
                t(
                  'Register an email address in your profile before signing in to the external app'
                )}
            </p>
            <Button onClick={() => void navigate({ to: '/profile' })}>
              {t('Go to profile')}
            </Button>
          </>
        )}
        {phase.kind === 'invalid' && (
          <>
            <h2 className='text-lg font-semibold'>
              {t('Sign-in request rejected')}
            </h2>
            <p className='text-muted-foreground text-sm'>
              {phase.message ||
                t(
                  'The sign-in request is not valid, please contact your administrator'
                )}
            </p>
            <Button
              variant='outline'
              onClick={() => void navigate({ to: '/' })}
            >
              {t('Back to Home')}
            </Button>
          </>
        )}
      </div>
    </AuthLayout>
  )
}
