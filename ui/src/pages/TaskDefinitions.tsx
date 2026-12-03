import { useEffect, useState } from "react";
import { api, type TaskDefinition } from "../api";

const TEMPLATE = `{
  "family": "acme-api",
  "launchType": "kata",
  "cpu": 1024,
  "memory": 2048,
  "volumes": [
    { "name": "api-data", "type": "block", "sizeGiB": 20 },
    { "name": "shared", "type": "virtiofs" }
  ],
  "containers": [
    {
      "name": "api",
      "image": "registry.example.com/acme/api:1.0.0",
      "essential": true,
      "memory": 1024,
      "portMappings": [{ "containerPort": 8080 }],
      "mountPoints": [
        { "sourceVolume": "api-data", "containerPath": "/var/lib/api" },
        { "sourceVolume": "shared", "containerPath": "/shared" }
      ]
    },
    {
      "name": "worker",
      "image": "registry.example.com/acme/worker:1.0.0",
      "essential": false,
      "memory": 512,
      "dependsOn": [{ "containerName": "api", "condition": "START" }],
      "mountPoints": [
        { "sourceVolume": "shared", "containerPath": "/shared", "readOnly": true }
      ]
    },
    {
      "name": "cache",
      "image": "redis:7",
      "essential": false,
      "memory": 256,
      "portMappings": [{ "containerPort": 6379 }]
    }
  ]
}`;

export default function TaskDefinitions() {
  const [defs, setDefs] = useState<TaskDefinition[]>([]);
  const [json, setJson] = useState(TEMPLATE);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);

  const load = async () => {
    const { taskDefinitions } = await api.listTaskDefinitions();
    setDefs(taskDefinitions);
  };

  useEffect(() => {
    load().catch(() => {});
  }, []);

  const register = async () => {
    setError("");
    setNotice("");
    setBusy(true);
    try {
      const parsed = JSON.parse(json);
      const def = await api.registerTaskDefinition(parsed);
      setNotice(`Registered ${def.family}:${def.revision}`);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Registration failed");
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <div className="page-head">
        <div>
          <h2>Task definitions</h2>
          <p>Immutable blueprints. Every registration creates a new revision, which is what makes rollback free.</p>
        </div>
      </div>

      <div className="grid-2">
        <div className="card">
          <div className="card-head">Register a revision</div>
          <div className="card-body">
            {error && <div className="error">{error}</div>}
            {notice && <div className="notice">{notice}</div>}
            <textarea
              value={json}
              onChange={(e) => setJson(e.target.value)}
              spellCheck={false}
            />
            <div className="inline">
              <button className="primary" onClick={register} disabled={busy}>
                {busy ? "Registering…" : "Register"}
              </button>
              <button onClick={() => setJson(TEMPLATE)}>Reset template</button>
              <span className="spacer" />
              <span className="muted mono" style={{ fontSize: 11 }}>
                validated server-side
              </span>
            </div>
          </div>
        </div>

        <div className="card">
          <div className="card-head">
            Registered
            <span className="pill">{defs.length}</span>
          </div>
          <div className="table-wrap">
            {defs.length === 0 ? (
              <div className="empty">Register your first task definition on the left.</div>
            ) : (
              <table>
                <thead>
                  <tr><th>Family</th><th>Rev</th><th>Containers</th><th>CPU</th><th>Memory</th><th>ID</th></tr>
                </thead>
                <tbody>
                  {defs.map((d) => (
                    <tr key={d.id}>
                      <td className="mono">{d.family}</td>
                      <td className="num mono">{d.revision}</td>
                      <td className="mono">
                        {d.spec.containers.map((c) => c.name).join(", ")}
                      </td>
                      <td className="num">{d.spec.cpu}</td>
                      <td className="num">{d.spec.memory}</td>
                      <td className="mono muted" style={{ fontSize: 11 }}>{d.id}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </div>
      </div>
    </>
  );
}
