import React, { useState, useCallback, useEffect } from 'react';
import { Button, Flash, FormControl, Heading } from '@primer/react';
import { SecretInput } from '@/components/SecretInput';
import { login, authConfig, type AuthConfig } from '@/lib/api';
import { stashReturnHash } from '@/lib/route';
import './login.css';

// AUTH_ERROR_TEXT maps the callback's coarse #auth_error tags to a sentence.
const AUTH_ERROR_TEXT: Record<string, string> = {
  state_mismatch: 'The sign-in expired or was already used — try again.',
  exchange_failed: 'The provider rejected the sign-in — try again.',
  not_allowed: 'This account is not on the allowlist for this server.',
  cancelled: 'The sign-in was cancelled at the provider.',
  disabled: 'This account has been disabled by an admin.',
  rate_limited: 'Too many sign-in attempts from your address — wait a minute and try again.',
  login_failed: 'Sign-in failed on the server — try again.',
};

// PROVIDER_LABEL spells a provider the way it spells itself; an unlisted one
// is capitalized.
const PROVIDER_LABEL: Record<string, string> = { google: 'Google', github: 'GitHub' };

export function providerLabel(p: string): string {
  return PROVIDER_LABEL[p] || p.charAt(0).toUpperCase() + p.slice(1);
}

// exchangeErrorTag maps a failed code exchange to the login page's message: 401
// is a used or expired code; anything else is not the code's fault.
export function exchangeErrorTag(e: unknown): string {
  const status = (e as { status?: number } | null)?.status;
  if (status === 401) return 'state_mismatch';
  if (status === 429) return 'rate_limited';
  return 'login_failed';
}

export function LoginPage({ onLogin, authError }: { onLogin: () => void; authError?: string }) {
  const [token, setTokenVal] = useState('');
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  // null while /auth/config is in flight; a failure shows as such with a retry,
  // since guessing token mode would offer a password box an OAuth server 400s.
  const [cfg, setCfg] = useState<AuthConfig | null>(null);
  const [cfgError, setCfgError] = useState(false);
  const [cfgAttempt, setCfgAttempt] = useState(0);

  useEffect(() => {
    let stale = false;
    setCfgError(false);
    authConfig()
      .then(c => { if (!stale) setCfg(c); })
      .catch(() => { if (!stale) setCfgError(true); });
    return () => { stale = true; };
  }, [cfgAttempt]);

  const handleSubmit = useCallback(async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setLoading(true);
    try {
      await login(token);
      onLogin();
    } catch (e) {
      const status = (e as { status?: number }).status;
      setError(status === 401 ? 'Token rejected. Check it and try again.'
        : status === 429 ? AUTH_ERROR_TEXT.rate_limited
        : status === 400 ? 'Reload to check sign-in options.'
        : status ? 'Sign-in unavailable. Try again later.'
        : 'Check your connection and try again.');
    } finally {
      setLoading(false);
    }
  }, [token, onLogin]);

  const oauthMsg = authError ? (AUTH_ERROR_TEXT[authError] || AUTH_ERROR_TEXT.login_failed) : '';

  return (
    <main className="login-page">
      <form className="login-card Box" onSubmit={handleSubmit}>
        <Heading as="h1" variant="large">Sign in</Heading>
        {oauthMsg ? <Flash variant="danger">{oauthMsg}</Flash> : null}
        {cfgError ? (
          <>
            <Flash variant="danger">Couldn&apos;t load the sign-in options from the server.</Flash>
            <Button block onClick={() => setCfgAttempt(n => n + 1)}>Retry</Button>
          </>
        ) : cfg?.mode === 'oauth' ? (
          (cfg.providers || []).map(p => (
            // A full-page navigation: the flow returns via the server's
            // redirect with a one-time code in the fragment.
            <Button
              key={p} block variant="primary"
              onClick={() => { stashReturnHash(); window.location.href = `/api/v1/auth/oauth/${p}/start`; }}
            >
              Continue with {providerLabel(p)}
            </Button>
          ))
        ) : cfg ? (
          <>
            <FormControl required>
              <FormControl.Label>Auth token</FormControl.Label>
              <SecretInput
                block
                value={token}
                autoFocus
                loading={loading || undefined}
                onChange={(e) => { setTokenVal(e.target.value); setError(''); }}
                validationStatus={error ? 'error' : undefined}
              />
              {error && <FormControl.Validation variant="error"><span role="alert">{error}</span></FormControl.Validation>}
              <FormControl.Caption>Check server output or ask your admin.</FormControl.Caption>
            </FormControl>
            <Button type="submit" variant="primary" block disabled={loading || !token.trim()}>Continue</Button>
          </>
        ) : null}
      </form>
    </main>
  );
}
