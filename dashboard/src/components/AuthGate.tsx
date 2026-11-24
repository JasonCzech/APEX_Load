import {
  Fragment,
  ReactNode,
  FormEvent,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";

import {
  ApiError,
  apiFetch,
  clearRecentApiFailures,
  openDesktopBrowserWithPreview,
  requestApiNavigation,
  resolveApiResourceUrl,
  type DevViewMode,
} from "../hooks/apiClient";
import { clearRecentClientErrors } from "../utils/clientErrorReporting";
import { AuthStatusState, requestAuthStatusRefresh } from "../hooks/useAuthStatus";
import { SessionCheckFailedNotice, SessionExpiredDialog, SessionExpiryNotice } from "./SessionRecovery";
import { getDesktopBridge, isDesktopSurface } from "../desktop/desktopBridge";
import type { DesktopShellEventHandlers } from "../desktop/useDesktopShellEvents";
import { useAuthApi } from "../hooks/api/useAuthApi";
import ErrorDiagnostic from "./ErrorDiagnostic";
import { clearPoolSessionNotes, poolSessionOwnerOf, setPoolSessionOwner } from "./poolSessionOwner";
import Logo from "./Logo";
import "./AuthGate.css";

// Server sign-in errors are terse machine strings; the card speaks in plain copy.
// Auto-redirect to Microsoft runs at most once per short window per tab. The
// in-memory guard alone resets on every landing, so when the browser drops the
// server's status/binding cookies (cookies blocked) each failed callback would
// land as "missing" and redirect again, bouncing until rate-limited. Storage
// failures (private mode, blocked storage) fall back to allowing the redirect.
const ENTRA_AUTO_REDIRECT_KEY = "apexload.entra.autoRedirectAt";
const ENTRA_AUTO_REDIRECT_WINDOW_MS = 2 * 60 * 1000;

function claimEntraAutoRedirect(now = Date.now()): boolean {
  try {
    const previous = Number(window.sessionStorage.getItem(ENTRA_AUTO_REDIRECT_KEY));
    if (Number.isFinite(previous) && previous > 0 && now - previous < ENTRA_AUTO_REDIRECT_WINDOW_MS) {
      return false;
    }
    window.sessionStorage.setItem(ENTRA_AUTO_REDIRECT_KEY, String(now));
  } catch {
    // Storage unavailable: keep the original single-landing behavior.
  }
  return true;
}

function clearEntraAutoRedirectMarker(): void {
  try {
    window.sessionStorage.removeItem(ENTRA_AUTO_REDIRECT_KEY);
  } catch {
    // Ignore unavailable storage.
  }
}

function localLoginErrorMessage(cause: unknown): string {
  if (cause instanceof ApiError) {
    if (cause.status === 401) return "Incorrect username or password.";
    if (cause.status === 429) return "Too many sign-in attempts. Wait a minute, then try again.";
  }
  return cause instanceof Error && cause.message ? cause.message : "Unable to sign in.";
}

function validatedTrustedHeaderLoginURL(loginURL: string | undefined): string {
  const trimmed = loginURL?.trim() || "";
  if (!trimmed) {
    throw new Error(
      "Desktop trusted-header sign-in requires an absolute upstream login URL. Configure the public gateway URL in the authentication settings.",
    );
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error(
      "Desktop trusted-header sign-in requires an absolute upstream login URL; a relative path would reopen the unauthenticated desktop loopback. Configure the public gateway URL in the authentication settings.",
    );
  }
  if (
    (parsed.protocol !== "http:" && parsed.protocol !== "https:") ||
    parsed.username ||
    parsed.password
  ) {
    throw new Error(
      "Desktop trusted-header sign-in requires an absolute http(s) upstream login URL without embedded credentials.",
    );
  }
  return parsed.toString();
}

export default function AuthGate({
  children,
  state,
  onDesktopHandlersChange,
  onAuthenticationChanged,
  devPersonaSignedOut = false,
  onDevPersonaLogin,
}: {
  children: ReactNode;
  state: AuthStatusState;
  onDesktopHandlersChange?: (
    handlers: DesktopShellEventHandlers | null,
  ) => void;
  onAuthenticationChanged?: () => void;
  devPersonaSignedOut?: boolean;
  onDevPersonaLogin?: (mode: DevViewMode) => void;
}) {
  const [logoutPending, setLogoutPending] = useState(false);
  const [loginPending, setLoginPending] = useState(false);
  const [loginError, setLoginError] = useState("");
  const loginErrorRef = useRef<HTMLParagraphElement | null>(null);
  useEffect(() => {
    if (loginError) loginErrorRef.current?.focus();
  }, [loginError]);
  // Notes about data pools a script editor left behind belong to the signed-in user: another user,
  // or signing out, forgets them. Set before any child's effects run, so an editor that opens in the
  // same commit never takes another user's notes, and again after every auth check (a dev persona
  // switch leaves the owner unknown until then). With authentication off there is one user.
  const sessionOwner = poolSessionOwnerOf(state, devPersonaSignedOut);
  const previousDiagnosticOwnerRef = useRef<string | null>(null);
  useLayoutEffect(() => {
    if (sessionOwner !== null) {
      if (
        previousDiagnosticOwnerRef.current !== null &&
        previousDiagnosticOwnerRef.current !== sessionOwner
      ) {
        clearRecentClientErrors();
        clearRecentApiFailures();
      }
      previousDiagnosticOwnerRef.current = sessionOwner;
      setPoolSessionOwner(sessionOwner);
    }
  }, [sessionOwner, state]);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [desktopOpenPending, setDesktopOpenPending] = useState(false);
  const [desktopOpenError, setDesktopOpenError] = useState("");
  const [desktopIntentError, setDesktopIntentError] = useState("");
  const desktopSurface = isDesktopSurface();
  const { login, getAuthStatus } = useAuthApi();
  const reloadAuthentication = onAuthenticationChanged ?? (() => window.location.reload());
  // Once the app has loaded for a signed-in user, losing the session (expiry,
  // revocation) or a failed re-check must not unmount it: unsaved work would be
  // lost. Keep it mounted and recover in place instead.
  const signedInIdentityRef = useRef<{ subject: string; workspaceKey?: string } | null>(null);
  let signedInIdentity = signedInIdentityRef.current;
  if (state.status === "ready") {
    if (state.auth.enabled && state.auth.authenticated) {
      const subject = state.auth.user?.subject || "";
      signedInIdentity = { subject, workspaceKey: state.auth.provider === "entra" ? subject : undefined };
    } else if (!state.auth.enabled && signedInIdentity?.workspaceKey !== undefined) {
      signedInIdentity = null;
    }
  }
  useLayoutEffect(() => {
    signedInIdentityRef.current = signedInIdentity;
  }, [signedInIdentity]);
  const appWasSignedIn = signedInIdentity !== null;
  // Status polling can see another account without first seeing a signed-out
  // response. A different Entra identity must get a fresh workspace tree.
  const workspace = <Fragment key={signedInIdentity?.workspaceKey}>{children}</Fragment>;
  // Resume the kept page once signed in again, unless a different identity
  // signed in: it must not inherit the previous user's page state.
  const resumeSignedInSession = (current: { user?: { subject?: string } } | null) => {
    if (current && (current.user?.subject || "") !== signedInIdentityRef.current?.subject) {
      window.location.reload();
      return;
    }
    requestAuthStatusRefresh();
  };
  const signInAgainLocally = async (nextUsername: string, nextPassword: string) => {
    const response = await login(nextUsername, nextPassword).catch((cause: unknown) => {
      throw new Error(localLoginErrorMessage(cause));
    });
    if (!response.authenticated) throw new Error("Authentication did not complete.");
    // Signed in: from here on, never report failure. If the identity check
    // fails, the in-place refresh re-checks and retries on its own.
    resumeSignedInSession(await getAuthStatus().catch(() => null));
  };
  const checkSessionAgain = async () => {
    setLoginError("");
    const current = await getAuthStatus();
    if (current.enabled && !current.authenticated) {
      throw new Error("Still signed out. Finish signing in, then check again.");
    }
    resumeSignedInSession(current);
  };
  const providerLabel =
    state.status === "ready" && state.auth.provider_name?.trim()
      ? state.auth.provider_name.trim()
      : state.status === "ready" && state.auth.mode === "oidc"
        ? "identity provider"
        : "access gateway";

  const microsoft = state.status === "ready" && state.auth.provider === "entra";
  const signedOut = typeof window !== "undefined" && new URLSearchParams(window.location.search).get("signed_out") === "1";
  const entraAccessMessage = microsoft && state.status === "ready"
    ? state.auth.session_status === "group_access_unavailable"
      ? "Microsoft group membership is unavailable. Contact your APEX Load administrator."
      : ["not_onboarded", "no_effective_access"].includes(state.auth.session_status ?? "")
        ? "Your Microsoft account has no APEX Load access. Contact an administrator."
        : ""
    : "";
  // Landing-card wording for Entra sign-in outcomes, which the server reports
  // through session_status. "invalid" covers both a failed callback (cancelled
  // at Microsoft, wrong tenant or account, an expired sign-in attempt) and a
  // session cookie that no longer verifies.
  const currentEntraSignInMessage = microsoft && state.status === "ready"
    ? state.auth.session_status === "invalid"
      ? "Your Microsoft sign-in did not complete or is no longer valid. Sign in with Microsoft again, using your work account for this organization."
      : state.auth.session_status === "unavailable"
        ? "Microsoft sign-in is temporarily unavailable. Try again in a few minutes."
        : state.auth.session_status === "expired"
          ? "Your APEX Load session has expired. Sign in with Microsoft again to continue."
          : ""
    : "";
  // The server's callback-outcome status is one-shot (cleared on the first
  // status read), so the next poll reports "missing". Keep the last outcome on
  // the landing card until the user signs in or starts a new sign-in.
  const [stickyEntraSignInMessage, setStickyEntraSignInMessage] = useState("");
  if (currentEntraSignInMessage && currentEntraSignInMessage !== stickyEntraSignInMessage) {
    setStickyEntraSignInMessage(currentEntraSignInMessage);
  }
  const entraSignInMessage = currentEntraSignInMessage
    || (microsoft && state.status === "ready" && !state.auth.authenticated && state.auth.session_status === "missing" ? stickyEntraSignInMessage : "");

  const blockedMessage =
    state.status === "ready" && state.auth.mode === "oidc"
      ? state.auth.session_status === "expired"
        ? `Your APEX Load session has expired. Sign in with ${providerLabel} again to continue.`
        : state.auth.session_status === "invalid"
          ? `APEX Load could not verify the local session cookie. Sign in with ${providerLabel} again to continue.`
          : state.auth.session_status === "not_onboarded"
            ? `Your ${providerLabel} sign-in is valid, but this APEX Load workspace has not onboarded your account.`
            : state.auth.session_status === "disabled"
              ? `Your APEX Load account is disabled. Sign out or contact an administrator to restore access.`
              : state.auth.session_status === "revoked"
                ? `This APEX Load session was revoked. Sign out and authenticate with ${providerLabel} again.`
                : state.auth.session_status === "blocked"
                  ? `Your ${providerLabel} sign-in is valid, but APEX Load could not grant local access.`
                  : `This dashboard is configured for native OIDC authentication. Complete sign-in with ${providerLabel} so APEX Load can establish your session.`
      : `This dashboard is configured for trusted-header authentication. Complete sign-in through the configured upstream ${providerLabel} so APEX Load receives your identity headers.`;

  const signOutLocalSession = async () => {
    if (
      state.status !== "ready" ||
      !state.auth.logout_url ||
      !state.auth.logout_csrf_token ||
      logoutPending
    )
      return;
    const loginUrl = state.auth.login_url
      ? resolveApiResourceUrl(state.auth.login_url)
      : "/";
    const localLogin = state.auth.mode === "local";
    setLoginError("");
    setLogoutPending(true);
    // Set once the browser is navigating away; Sign out then stays disabled so
    // a second click cannot POST logout against the already-cleared session.
    let navigating = false;
    try {
      const response = await apiFetch(
        resolveApiResourceUrl(state.auth.logout_url),
        {
          method: "POST",
          credentials: "include",
          headers: { "X-APEXLoad-CSRF-Token": state.auth.logout_csrf_token },
        },
      );
      const payload = (await response.json().catch(() => null)) as {
        redirect_url?: string;
        error?: string;
      } | null;
      if (!response.ok) {
        const detail = payload?.error?.trim();
        throw new Error(
          detail
            ? `Unable to clear the current session: ${detail}`
            : `Unable to clear the current session (HTTP ${response.status}).`,
        );
      }
      clearPoolSessionNotes();
      clearRecentClientErrors();
      clearRecentApiFailures();
      if (localLogin) reloadAuthentication();
      else {
        const destination = payload?.redirect_url ? resolveApiResourceUrl(payload.redirect_url) : microsoft ? "/?signed_out=1" : loginUrl;
        try {
          window.location.assign(destination);
          navigating = true;
        } catch {
          // The server already cleared the session; only the redirect failed.
          if (microsoft) {
            setLoginError("You are signed out of APEX Load, but the browser could not open the sign-out page. Reload the page to continue.");
            return;
          }
          throw new Error("The sign-out redirect could not be opened.");
        }
      }
    } catch (cause: unknown) {
      if (localLogin || microsoft) {
        const detail = cause instanceof Error && cause.message
          ? cause.message
          : "The controller did not return an error detail.";
        setLoginError(
          `${detail} The local session cookie was not cleared; check the controller connection and try again.`,
        );
      } else {
        clearPoolSessionNotes();
        clearRecentClientErrors();
        clearRecentApiFailures();
        window.location.assign(loginUrl);
      }
    } finally {
      if ((localLogin || microsoft) && !navigating) {
        setLogoutPending(false);
      }
    }
  };

  const openAuthenticatedBrowser = useCallback(async () => {
    const bridge = getDesktopBridge();
    setDesktopOpenPending(true);
    setDesktopOpenError("");
    try {
      if (state.status === "ready" && state.auth.mode === "trusted_headers") {
        if (!bridge?.OpenURL) {
          throw new Error("Desktop browser launch is unavailable");
        }
        await bridge.OpenURL(
          validatedTrustedHeaderLoginURL(state.auth.login_url),
        );
      } else if (bridge?.OpenInBrowser) {
        // OIDC and auth-diagnostic launches must use the one-time bootstrap so
        // the system-browser tab gets its port-scoped desktop capability.
        await openDesktopBrowserWithPreview(bridge);
      } else {
        throw new Error("Desktop browser launch is unavailable");
      }
    } catch (cause: unknown) {
      const detail =
        cause instanceof Error && cause.message ? ` ${cause.message}` : "";
      setDesktopOpenError(
        `Could not open the authenticated dashboard.${detail} Open the public controller gateway in your browser, or configure Dev Bypass or Local Test Login and restart the desktop controller.`,
      );
    } finally {
      setDesktopOpenPending(false);
    }
  }, [state]);
  const desktopWorkspaceBlocked =
    desktopSurface &&
    (state.status === "error" ||
      (state.status === "ready" &&
        state.auth.enabled &&
        !state.auth.authenticated));
  const desktopLocalLoginBlocked =
    desktopSurface &&
    state.status === "ready" &&
    state.auth.enabled &&
    state.auth.mode === "local" &&
    !state.auth.authenticated;
  const reportBlockedDesktopIntent = useCallback(() => {
    setDesktopIntentError(
      desktopLocalLoginBlocked
        ? "This native command needs the embedded workspace. Sign in with Local Test Login here, then try the command again."
        : "This native command needs the embedded workspace, which is unavailable with the current desktop authentication. Open the authenticated dashboard in your browser, or configure Dev Bypass or Local Test Login and restart the desktop controller.",
    );
  }, [desktopLocalLoginBlocked]);
  const gatedDesktopHandlers = useMemo<DesktopShellEventHandlers>(
    () => ({
      onMenuOpenBrowser: openAuthenticatedBrowser,
      onMenuAction: reportBlockedDesktopIntent,
      onOpenFile: reportBlockedDesktopIntent,
      onOpenURL: reportBlockedDesktopIntent,
      onOpenRecent: reportBlockedDesktopIntent,
      onRecentsChanged: () => undefined,
    }),
    [openAuthenticatedBrowser, reportBlockedDesktopIntent],
  );
  useLayoutEffect(() => {
    if (!onDesktopHandlersChange) return undefined;
    onDesktopHandlersChange(
      desktopWorkspaceBlocked ? gatedDesktopHandlers : null,
    );
    return () => onDesktopHandlersChange(null);
  }, [
    desktopWorkspaceBlocked,
    gatedDesktopHandlers,
    onDesktopHandlersChange,
  ]);

  const beginOIDCLogin = useCallback(async () => {
    if (state.status !== "ready" || !state.auth.login_url) return;
    setLoginPending(true);
    setLoginError("");
    setStickyEntraSignInMessage("");
    try {
      const loginURL = new URL(resolveApiResourceUrl(state.auth.login_url));
      if (typeof window !== "undefined") {
        const returnURL = new URL(window.location.href);
        returnURL.searchParams.delete("signed_out");
        const returnTo = `${returnURL.pathname}${returnURL.search}${returnURL.hash}`;
        loginURL.searchParams.set("return_to", returnTo || "/");
      }
      const redirectURL = await requestApiNavigation(loginURL.toString());
      window.location.assign(redirectURL);
    } catch (cause: unknown) {
      setLoginError(
        cause instanceof Error
          ? cause.message
          : "Could not start authentication.",
      );
    } finally {
      setLoginPending(false);
    }
  }, [state]);

  const entraLandingChecked = useRef(false);
  useEffect(() => {
    if (!microsoft || state.status !== "ready" || entraLandingChecked.current) return;
    entraLandingChecked.current = true;
    if (state.auth.authenticated) {
      clearEntraAutoRedirectMarker();
      return;
    }
    if (!desktopSurface && !appWasSignedIn && state.auth.auto_redirect && state.auth.session_status === "missing" && !signedOut
      && claimEntraAutoRedirect()) {
      void beginOIDCLogin();
    }
  }, [microsoft, state, desktopSurface, appWasSignedIn, signedOut, beginOIDCLogin]);

  const submitLocalLogin = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (loginPending) return;
    setLoginPending(true);
    setLoginError("");
    try {
      if (
        state.status === "ready" &&
        state.auth.mode === "dev" &&
        devPersonaSignedOut
      ) {
        const normalizedUsername = username.trim().toLowerCase();
        const previewMode =
          normalizedUsername === "admin" && password === "admin"
            ? "admin"
            : normalizedUsername === "dev" && password === "dev"
              ? "user"
              : undefined;
        if (!previewMode) {
          throw new Error("Incorrect persona username or password. Use one of the test credentials below.");
        }
        onDevPersonaLogin?.(previewMode);
        return;
      }
      const response = await login(username, password);
      if (!response.authenticated) throw new Error("Authentication did not complete.");
      reloadAuthentication();
    } catch (cause: unknown) {
      // Clear the rejected password and take focus to the reason.
      setPassword("");
      setLoginError(localLoginErrorMessage(cause));
    } finally {
      setLoginPending(false);
    }
  };

  if (state.status === "loading") {
    return (
      <div className="auth-gate-shell">
        <section className="auth-gate-card auth-gate-card--loading" aria-busy="true">
          <div className="auth-gate-brand">
            <Logo size={32} title="APEX Load" />
            <p className="auth-gate-kicker">APEX Load Access</p>
          </div>
          <h1>Checking access</h1>
          <p role="status">
            Confirming your upstream authentication context before loading the
            dashboard.
          </p>
        </section>
      </div>
    );
  }

  if (state.status === "error" && appWasSignedIn) {
    return <>{workspace}<SessionCheckFailedNotice message={state.message} onRetry={requestAuthStatusRefresh} /></>;
  }

  if (state.status === "error") {
    return (
      <div className="auth-gate-shell">
        <section className="auth-gate-card auth-gate-card--error">
          <div className="auth-gate-brand">
            <Logo size={32} title="APEX Load" />
            <p className="auth-gate-kicker">APEX Load Access</p>
          </div>
          <h1>Authentication check failed</h1>
          <ErrorDiagnostic diagnostic={state.diagnostic} compact />
          <p>
            <button className="auth-gate-action" type="button" onClick={requestAuthStatusRefresh}>Retry now</button>
          </p>
          <p className="auth-gate-note">APEX Load also retries automatically every minute.</p>
          {desktopSurface && (
            <p>
              <button
                className="auth-gate-action"
                type="button"
                onClick={openAuthenticatedBrowser}
                disabled={desktopOpenPending}
              >
                {desktopOpenPending
                  ? "Opening browser…"
                  : "Open dashboard in system browser"}
              </button>
            </p>
          )}
          {desktopOpenError && <p role="alert">{desktopOpenError}</p>}
          {desktopIntentError && <p role="alert">{desktopIntentError}</p>}
        </section>
      </div>
    );
  }

  if (state.auth.mode === "dev" && devPersonaSignedOut) {
    return (
      <div className="auth-gate-shell">
        <section className="auth-gate-card auth-gate-card--blocked">
          <div className="auth-gate-brand">
            <Logo size={32} title="APEX Load" />
            <p className="auth-gate-kicker">APEX Load Dev Access</p>
          </div>
          <h1>Choose a test persona</h1>
          <p>Sign in as a development persona to continue to the dashboard.</p>
          <form className="auth-gate-form" onSubmit={submitLocalLogin}>
            <label>
              <span>Username</span>
              <input autoComplete="username" value={username} onChange={(event) => setUsername(event.target.value)} disabled={loginPending} required />
            </label>
            <label>
              <span>Password</span>
              <input type="password" autoComplete="current-password" value={password} onChange={(event) => setPassword(event.target.value)} disabled={loginPending} required />
            </label>
            <button className="auth-gate-action" type="submit" disabled={loginPending}>
              {loginPending ? "Signing in…" : "Sign in"}
            </button>
          </form>
          {loginError && <p ref={loginErrorRef} tabIndex={-1} className="auth-gate-error" role="alert">{loginError}</p>}
          <div className="auth-gate-personas" aria-label="Development test credentials">
            <strong>Test credentials</strong>
            <ul>
              <li><code>admin/admin</code><span>System administrator preview</span></li>
              <li><code>dev/dev</code><span>Workspace editor preview</span></li>
            </ul>
          </div>
        </section>
      </div>
    );
  }

  if (state.auth.enabled && !state.auth.authenticated && appWasSignedIn && !desktopSurface) {
    const auth = state.auth;
    const accessInterruption = entraAccessMessage || (microsoft && ["disabled", "revoked"].includes(auth.session_status ?? "") ? blockedMessage : "");
    const continueToProvider = auth.mode === "oidc" && auth.login_url
      ? () => { void beginOIDCLogin(); }
      : auth.login_url
        ? () => window.location.assign(resolveApiResourceUrl(auth.login_url!))
        : undefined;
    return (
      <>
        {workspace}
        <SessionExpiredDialog mode={auth.mode} providerLabel={providerLabel} onLocalSignIn={signInAgainLocally} onContinueToProvider={continueToProvider} onCheckAgain={checkSessionAgain}
          accessInterruption={accessInterruption} onSignOut={microsoft && auth.logout_url && auth.logout_csrf_token ? signOutLocalSession : undefined}
          signOutPending={logoutPending} providerPending={loginPending} providerError={loginError} />
      </>
    );
  }

  if (state.auth.enabled && !state.auth.authenticated) {
    if (state.auth.mode === "local") {
      return (
        <div className="auth-gate-shell">
          <section className="auth-gate-card auth-gate-card--blocked">
            <div className="auth-gate-brand">
              <Logo size={32} title="APEX Load" />
              <p className="auth-gate-kicker">APEX Load Local Access</p>
            </div>
            <h1>Choose a test persona</h1>
            <p>Local Test Login is for non-production testing. Sign in with one of the seeded database-backed identities.</p>
            <form className="auth-gate-form" onSubmit={submitLocalLogin}>
              <label>
                <span>Username</span>
                <input autoComplete="username" value={username} onChange={(event) => setUsername(event.target.value)} disabled={loginPending} required />
              </label>
              <label>
                <span>Password</span>
                <input type="password" autoComplete="current-password" value={password} onChange={(event) => setPassword(event.target.value)} disabled={loginPending} required />
              </label>
              <button className="auth-gate-action" type="submit" disabled={loginPending}>
                {loginPending ? "Signing in…" : "Sign in"}
              </button>
            </form>
            {loginError && <p ref={loginErrorRef} tabIndex={-1} className="auth-gate-error" role="alert">{loginError}</p>}
            {desktopOpenError && <p className="auth-gate-error" role="alert">{desktopOpenError}</p>}
            {desktopIntentError && <p className="auth-gate-error" role="alert">{desktopIntentError}</p>}
            {state.auth.logout_url && state.auth.logout_csrf_token && (
              <button className="auth-gate-session-clear" type="button" onClick={signOutLocalSession} disabled={logoutPending}>
                {logoutPending ? "Clearing session…" : "Clear current local session"}
              </button>
            )}
            <div className="auth-gate-personas" aria-label="Local test credentials">
              <strong>Test credentials</strong>
              <ul>
                <li><code>admin/admin</code><span>System administrator</span></li>
                <li><code>domainadmin/domainadmin</code><span>Default Domain administrator</span></li>
                <li><code>user/user</code><span>Read-only default workspace</span></li>
                <li><code>dev/dev</code><span>Default workspace editor</span></li>
              </ul>
            </div>
          </section>
        </div>
      );
    }
    if (
      desktopSurface &&
      (state.auth.mode === "oidc" || state.auth.mode === "trusted_headers")
    ) {
      return (
        <div className="auth-gate-shell">
          <section className="auth-gate-card auth-gate-card--blocked">
            <div className="auth-gate-brand">
              <Logo size={32} title="APEX Load" />
              <p className="auth-gate-kicker">APEX Load Desktop Access</p>
            </div>
            <h1>Continue in your browser</h1>
            <p>
              {state.auth.mode === "oidc"
                ? "Native OIDC sessions are established in the system browser and are not shared with the embedded desktop webview."
                : "Trusted-header authentication requires an upstream gateway, which the desktop loopback connection does not traverse."}
            </p>
            <p>
              <button
                className="auth-gate-action"
                type="button"
                onClick={openAuthenticatedBrowser}
                disabled={desktopOpenPending}
              >
                {desktopOpenPending
                  ? "Opening browser…"
                  : "Open authenticated dashboard"}
              </button>
            </p>
            <p className="auth-gate-note">
              To use the embedded desktop workspace, configure Dev Bypass or
              Local Test Login and restart the desktop controller.
            </p>
            {desktopOpenError && <p role="alert">{desktopOpenError}</p>}
            {desktopIntentError && <p role="alert">{desktopIntentError}</p>}
          </section>
        </div>
      );
    }
    return (
      <div className="auth-gate-shell">
        <section className="auth-gate-card auth-gate-card--blocked">
          <div className="auth-gate-brand">
            <Logo size={32} title="APEX Load" />
            <p className="auth-gate-kicker">APEX Load Access</p>
          </div>
          <h1>Sign-in required</h1>
          <p>{microsoft && signedOut
            ? "You signed out of APEX Load."
            : entraAccessMessage || entraSignInMessage || (microsoft && state.auth.session_status === "missing"
              ? "Use your Microsoft account to access APEX Load."
              : blockedMessage)}</p>
          {state.auth.login_url && state.auth.mode === "oidc" && (
            <p>
              <button
                className="auth-gate-action"
                type="button"
                onClick={() => {
                  void beginOIDCLogin();
                }}
                disabled={loginPending}
              >
                {loginPending
                  ? "Opening sign-in…"
                  : microsoft ? "Sign in with Microsoft" : `Continue to ${providerLabel}`}
              </button>
            </p>
          )}
          {state.auth.login_url && state.auth.mode !== "oidc" && (
            <p>
              <a
                className="auth-gate-action"
                href={resolveApiResourceUrl(state.auth.login_url)}
              >
                Continue to {providerLabel}
              </a>
            </p>
          )}
          {loginError && <p ref={loginErrorRef} tabIndex={-1} role="alert">{loginError}</p>}
          {desktopOpenError && <p role="alert">{desktopOpenError}</p>}
          {desktopIntentError && <p role="alert">{desktopIntentError}</p>}
          {state.auth.logout_url && state.auth.logout_csrf_token && (
            <p>
              <button
                className="auth-gate-action"
                type="button"
                onClick={signOutLocalSession}
                disabled={logoutPending}
              >
                {logoutPending ? "Signing out…" : microsoft ? "Sign out" : "Sign out local session"}
              </button>
            </p>
          )}
          <p className="auth-gate-note">
            Current auth mode: {state.auth.mode.replace("_", " ")}
          </p>
        </section>
      </div>
    );
  }

  return (
    <>
      {workspace}
      {state.auth.enabled && state.auth.authenticated && <SessionExpiryNotice expiresAt={state.auth.session_expires_at} />}
    </>
  );
}
