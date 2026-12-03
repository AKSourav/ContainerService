import { useEffect, useState } from "react";
import { api, type Secret } from "../api";
import { useAuth } from "../auth";

export default function Settings() {
  const { me, refresh } = useAuth();
  const [secrets, setSecrets] = useState<Secret[]>([]);
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [token, setToken] = useState("");
  const [error, setError] = useState("");

  const load = async () => {
    const { secrets } = await api.listSecrets();
    setSecrets(secrets);
  };

  useEffect(() => {
    load().catch(() => {});
  }, []);

  const act = async (fn: () => Promise<unknown>) => {
    setError("");
    try {
      await fn();
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Action failed");
    }
  };

  return (
    <>
      <div className="page-head">
        <div>
          <h2>Settings</h2>
          <p>API credentials and tenant secrets.</p>
        </div>
      </div>

      {error && <div className="error">{error}</div>}

      <div className="grid-2">
        <div className="card">
          <div className="card-head">API key</div>
          <div className="card-body">
            <p className="muted" style={{ margin: 0, fontSize: 13.5 }}>
              Use this with <code className="mono">ecsctl</code> and CI. The secret is shown once;
              only a hash is stored.
            </p>
            <div className="mono muted">current key: {me?.apiKeyId || "none"}</div>
            {token && <div className="notice">ECS_TOKEN={token}</div>}
            <div>
              <button
                onClick={() =>
                  act(async () => {
                    const r = await api.rotateKey();
                    setToken(r.token);
                    await refresh();
                  })
                }
              >
                Rotate API key
              </button>
            </div>
          </div>
        </div>

        <div className="card">
          <div className="card-head">Secrets</div>
          <div className="card-body">
            <p className="muted" style={{ margin: 0, fontSize: 13.5 }}>
              Encrypted at rest with AES-256-GCM and injected as environment variables. Values are
              never readable back through the API.
            </p>
            <div className="row">
              <label>
                Name
                <input value={name} onChange={(e) => setName(e.target.value)} placeholder="DB_PASSWORD" />
              </label>
              <label>
                Value
                <input
                  type="password"
                  value={value}
                  onChange={(e) => setValue(e.target.value)}
                  placeholder="••••••••"
                />
              </label>
              <button
                className="primary"
                disabled={!name || !value}
                onClick={() =>
                  act(async () => {
                    await api.putSecret(name, value);
                    setName("");
                    setValue("");
                  })
                }
              >
                Save
              </button>
            </div>

            {secrets.length === 0 ? (
              <div className="empty">No secrets stored.</div>
            ) : (
              <div className="table-wrap">
                <table>
                  <thead><tr><th>Name</th><th>Created</th><th></th></tr></thead>
                  <tbody>
                    {secrets.map((s) => (
                      <tr key={s.id}>
                        <td className="mono">{s.name}</td>
                        <td className="muted mono">{new Date(s.createdAt).toLocaleDateString()}</td>
                        <td>
                          <button
                            className="sm danger"
                            onClick={() => act(() => api.deleteSecret(s.name))}
                          >
                            Delete
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </div>
      </div>

      <div className="card">
        <div className="card-head">Quota</div>
        <div className="table-wrap">
          <table>
            <thead><tr><th>Resource</th><th>In use</th><th>Limit</th></tr></thead>
            <tbody>
              <tr><td>CPU units</td><td className="num">{me?.usage.cpu}</td><td className="num">{me?.quota.maxCpu}</td></tr>
              <tr><td>Memory MiB</td><td className="num">{me?.usage.memory}</td><td className="num">{me?.quota.maxMemory}</td></tr>
              <tr><td>Concurrent tasks</td><td className="num">{me?.usage.tasks}</td><td className="num">{me?.quota.maxTasks}</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </>
  );
}
