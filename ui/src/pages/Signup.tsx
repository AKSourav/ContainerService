import { useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useAuth } from "../auth";

export default function Signup() {
  const { signup } = useAuth();
  const nav = useNavigate();
  const [org, setOrg] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      await signup(email, password, org);
      nav("/");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Sign up failed");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth-shell">
      <form className="auth-card" onSubmit={submit}>
        <div className="brand">ecs control plane</div>
        <div>
          <h1>Create account</h1>
          <p className="sub">
            You get an isolated tenant, a quota, and an API key for the CLI.
          </p>
        </div>

        {error && <div className="error">{error}</div>}

        <div className="form">
          <label>
            Organization
            <input
              value={org}
              onChange={(e) => setOrg(e.target.value)}
              placeholder="Acme Inc"
              required
            />
          </label>
          <label>
            Email
            <input
              type="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="you@company.com"
              autoComplete="email"
              required
            />
          </label>
          <label>
            Password
            <input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              placeholder="at least 8 characters"
              autoComplete="new-password"
              minLength={8}
              required
            />
          </label>
          <button className="primary" type="submit" disabled={busy}>
            {busy ? "Creating…" : "Create account"}
          </button>
        </div>

        <p className="sub">
          Already registered? <Link to="/login">Sign in</Link>
        </p>
      </form>
    </div>
  );
}
