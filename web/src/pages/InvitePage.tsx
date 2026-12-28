import { useEffect, useRef, useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { api, ApiError, type User } from "../api";
import { useApp } from "../app-state";
import { useI18n, type MsgKey } from "../i18n";

const errorKeys: Record<string, MsgKey> = {
  invite_invalid: "inviteInvalid",
  invite_used: "inviteUsedError",
  invite_expired: "inviteExpiredError",
  email_taken: "inviteEmailTaken",
};

type Phase = "waiting" | "confirm" | "accepting" | "setup" | "error";

/**
 * Landing page of an invite link (/invite#<token>). Opening it spends the
 * invite: the account is created with a generated password and signed in,
 * then the person can adjust the email and password.
 */
export default function InvitePage() {
  const { t } = useI18n();
  const { user, ready, setUser } = useApp();
  const navigate = useNavigate();
  // The token lives in the fragment, which the browser never sends to a server.
  const [token] = useState(() => window.location.hash.slice(1));
  const [phase, setPhase] = useState<Phase>("waiting");
  const [error, setError] = useState("");
  const [invitedEmail, setInvitedEmail] = useState("");
  const [account, setAccount] = useState<{ email: string; password: string } | null>(null);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [formError, setFormError] = useState("");
  const [busy, setBusy] = useState(false);
  const started = useRef(false); // StrictMode runs effects twice; accept once

  useEffect(() => {
    // The link is single-use: keep it out of the address bar and history.
    if (window.location.hash) history.replaceState(null, "", window.location.pathname);
  }, []);

  async function accept() {
    started.current = true;
    setPhase("accepting");
    try {
      const r = await api.post<{ user: User; password: string }>("/auth/invite", { token });
      setUser(r.user);
      setAccount({ email: r.user.email, password: r.password });
      setEmail(r.user.email);
      setPassword(r.password);
      setPhase("setup");
    } catch (err) {
      fail(err);
    }
  }

  function fail(err: unknown) {
    const code = typeof err === "string" ? err : err instanceof ApiError ? err.code : "";
    setError(errorKeys[code] ? t(errorKeys[code]) : err instanceof Error ? err.message : String(err));
    setPhase("error");
  }

  useEffect(() => {
    if (!ready || started.current) return;
    if (!token) {
      started.current = true;
      setError(t("inviteInvalid"));
      setPhase("error");
    } else if (user) {
      // Don't silently sign someone out, and don't offer a link that is
      // already spent (e.g. the person opened their own invite again).
      started.current = true;
      api
        .post<{ email: string; status: string }>("/auth/invite/status", { token })
        .then((r) => {
          if (r.status === "pending") {
            setInvitedEmail(r.email);
            setPhase("confirm");
          } else fail(r.status === "used" ? "invite_used" : "invite_expired");
        })
        .catch(fail);
    } else {
      void accept();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready]);

  async function save(e: FormEvent) {
    e.preventDefault();
    if (!account) return;
    if (email.trim().toLowerCase() === account.email && password === account.password) {
      navigate("/", { replace: true });
      return;
    }
    setBusy(true);
    setFormError("");
    try {
      const r = await api.patch<{ user: User }>("/me", {
        current_password: account.password,
        email,
        new_password: password,
      });
      setUser(r.user);
      navigate("/", { replace: true });
    } catch (err) {
      setFormError(err instanceof ApiError ? err.message : String(err));
      setBusy(false);
    }
  }

  if (phase === "setup") {
    return (
      <div className="auth-card card">
        <h1>{t("welcome")}</h1>
        <p className="muted">{t("inviteSetupHint")}</p>
        <form onSubmit={save} className="form">
          <label>
            {t("email")}
            <input type="email" autoComplete="email" required value={email} onChange={(e) => setEmail(e.target.value)} />
          </label>
          <label>
            {t("password")}
            {/* Visible on purpose: the person needs to see the generated password. */}
            <input
              type="text"
              autoComplete="new-password"
              spellCheck={false}
              minLength={8}
              maxLength={256}
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </label>
          {formError && <p className="form-error">{formError}</p>}
          <button className="btn primary" disabled={busy}>
            {t("continue")}
          </button>
        </form>
      </div>
    );
  }

  return (
    <div className="auth-card card">
      <h1>{t("welcome")}</h1>
      {(phase === "waiting" || phase === "accepting") && <p className="muted">{t("acceptingInvite")}</p>}
      {phase === "confirm" && (
        <>
          <p>
            {t("inviteSignedInAs")} <strong>{user?.email}</strong>.
          </p>
          <p>
            {t("inviteFor")} <strong>{invitedEmail}</strong>.
          </p>
          <p className="muted">{t("inviteSwitchAccount")}</p>
          <div className="row">
            <button className="btn primary" onClick={() => void accept()}>
              {t("acceptInvite")}
            </button>
            <Link className="btn" to="/">
              {t("cancel")}
            </Link>
          </div>
        </>
      )}
      {phase === "error" && (
        <>
          <p className="form-error">{error}</p>
          {user ? <Link to="/">{t("toLibrary")}</Link> : <Link to="/login">{t("signIn")}</Link>}
        </>
      )}
    </div>
  );
}
