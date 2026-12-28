import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { api, ApiError, type Invite, type Role, type User } from "../api";
import { useI18n, type MsgKey } from "../i18n";
import { formatDate } from "../util";

interface Created {
  invite: Invite;
  url: string;
}

export default function MembersPage() {
  const { t, lang } = useI18n();
  const [invites, setInvites] = useState<Invite[] | null>(null);
  const [users, setUsers] = useState<User[] | null>(null);
  const [error, setError] = useState("");
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<Role>("member");
  const [busy, setBusy] = useState(false);
  const [created, setCreated] = useState<Created | null>(null);

  const load = useCallback(() => {
    api
      .get<{ items: Invite[] }>("/admin/invites")
      .then((r) => setInvites(r.items))
      .catch((e) => setError(e.message));
    api
      .get<{ items: User[] }>("/admin/users")
      .then((r) => setUsers(r.items))
      .catch((e) => setError(e.message));
  }, []);
  useEffect(load, [load]);

  async function invite(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      setCreated(await api.post<Created>("/admin/invites", { email, role }));
      setEmail("");
      setRole("member");
      load();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function revoke(inv: Invite) {
    if (!confirm(t("revokeConfirm"))) return;
    try {
      await api.del(`/admin/invites/${inv.id}`);
      if (created?.invite.id === inv.id) setCreated(null);
      load();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : String(err));
    }
  }

  return (
    <div>
      <h1>{t("members")}</h1>
      <div className="card padded">
        <p className="muted">{t("inviteHint")}</p>
        <form className="inline-form" onSubmit={invite}>
          <input
            type="email"
            placeholder={t("email")}
            required
            value={email}
            onChange={(e) => setEmail(e.target.value)}
          />
          <select value={role} onChange={(e) => setRole(e.target.value as Role)} aria-label={t("role")}>
            <option value="member">{t("role_member")}</option>
            <option value="admin">{t("role_admin")}</option>
          </select>
          <button className="btn primary" disabled={busy}>
            {t("invite")}
          </button>
        </form>
        {created && <InviteLink created={created} />}
      </div>

      {error && <p className="form-error">{error}</p>}

      <h2>{t("invites")}</h2>
      {!invites && !error && <p className="muted">{t("loading")}</p>}
      {invites?.length === 0 && <p className="muted">{t("noInvites")}</p>}
      {invites && invites.length > 0 && (
        <table className="table">
          <thead>
            <tr>
              <th>{t("email")}</th>
              <th>{t("status")}</th>
              <th>{t("role")}</th>
              <th>{t("invitedBy")}</th>
              <th>{t("created")}</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {invites.map((inv) => (
              <tr key={inv.id}>
                <td>
                  {inv.email}
                  {inv.user_email && inv.user_email !== inv.email && (
                    <div className="muted small">→ {inv.user_email}</div>
                  )}
                </td>
                <td>
                  <span className={`status status-invite-${inv.status}`}>{t(`invite_${inv.status}` as MsgKey)}</span>
                  {inv.status === "pending" && (
                    <div className="muted small">
                      {t("expires")} {formatDate(inv.expires_at, lang)}
                    </div>
                  )}
                </td>
                <td>{t(`role_${inv.role}` as MsgKey)}</td>
                <td className="muted">{inv.created_by ?? "—"}</td>
                <td className="muted">{formatDate(inv.created_at, lang)}</td>
                <td>
                  {inv.status === "pending" && (
                    <button className="btn small danger" onClick={() => revoke(inv)}>
                      {t("revoke")}
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      <h2>{t("members")}</h2>
      {users && (
        <table className="table">
          <thead>
            <tr>
              <th>{t("email")}</th>
              <th>{t("name")}</th>
              <th>{t("role")}</th>
              <th>{t("created")}</th>
            </tr>
          </thead>
          <tbody>
            {users.map((u) => (
              <tr key={u.id}>
                <td>{u.email}</td>
                <td>{u.display_name || "—"}</td>
                <td>{t(`role_${u.role}` as MsgKey)}</td>
                <td className="muted">{formatDate(u.created_at, lang)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

/** The freshly created link: shown once, with copy and send-by-email. */
function InviteLink({ created }: { created: Created }) {
  const { t, lang } = useI18n();
  const input = useRef<HTMLInputElement>(null);
  const [copied, setCopied] = useState(false);
  const { invite, url } = created;

  useEffect(() => setCopied(false), [url]);

  async function copy() {
    try {
      await navigator.clipboard.writeText(url);
    } catch {
      // Clipboard API needs a secure context; fall back to the selection.
      input.current?.select();
      document.execCommand("copy");
    }
    setCopied(true);
  }

  // Opens the admin's own mail app with a ready-to-send message.
  const body = `${t("inviteMailBody")}\n\n${url}\n\n${t("expires")}: ${formatDate(invite.expires_at, lang)}`;
  const mailto =
    `mailto:${invite.email}?subject=${encodeURIComponent(t("inviteMailSubject"))}` +
    `&body=${encodeURIComponent(body)}`;

  return (
    <div className="invite-link">
      <p>
        {t("inviteLinkFor")} <strong>{invite.email}</strong>
      </p>
      <div className="inline-form">
        <input ref={input} readOnly value={url} onFocus={(e) => e.target.select()} aria-label={t("inviteLinkFor")} />
        <button type="button" className="btn" onClick={copy}>
          {copied ? t("copied") : t("copy")}
        </button>
        <a className="btn" href={mailto}>
          {t("sendByEmail")}
        </a>
      </div>
      <p className="muted small">{t("inviteLinkNote")}</p>
    </div>
  );
}
