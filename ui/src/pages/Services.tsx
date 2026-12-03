import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { api, type ServiceRow, type TaskDefinition } from "../api";

export default function Services() {
  const [rows, setRows] = useState<ServiceRow[]>([]);
  const [defs, setDefs] = useState<TaskDefinition[]>([]);
  const [name, setName] = useState("");
  const [defId, setDefId] = useState("");
  const [count, setCount] = useState(2);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const load = async () => {
    const [s, d] = await Promise.all([api.listServices(), api.listTaskDefinitions()]);
    setRows(s.services);
    setDefs(d.taskDefinitions);
    if (!defId && d.taskDefinitions.length) {
      setDefId(d.taskDefinitions[d.taskDefinitions.length - 1].id);
    }
  };

  useEffect(() => {
    load().catch(() => {});
    const timer = setInterval(() => load().catch(() => {}), 3000);
    return () => clearInterval(timer);
  }, []);

  const create = async () => {
    setError("");
    setBusy(true);
    try {
      await api.createService(name, defId, count);
      setName("");
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not create the service");
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <div className="page-head">
        <div>
          <h2>Services</h2>
          <p>A service keeps N replicas alive. Each replica is its own microVM.</p>
        </div>
      </div>

      <div className="card">
        <div className="card-head">Create a service</div>
        <div className="card-body">
          {error && <div className="error">{error}</div>}
          {defs.length === 0 ? (
            <div className="empty">
              You need a task definition first — <Link to="/task-definitions">register one</Link>.
            </div>
          ) : (
            <div className="row">
              <label>
                Name
                <input
                  value={name}
                  onChange={(e) => setName(e.target.value.toLowerCase())}
                  placeholder="api"
                />
              </label>
              <label>
                Task definition
                <select value={defId} onChange={(e) => setDefId(e.target.value)}>
                  {defs.map((d) => (
                    <option key={d.id} value={d.id}>
                      {d.family}:{d.revision}
                    </option>
                  ))}
                </select>
              </label>
              <label>
                Desired count
                <input
                  type="number"
                  min={0}
                  value={count}
                  onChange={(e) => setCount(Number(e.target.value))}
                />
              </label>
              <button className="primary" onClick={create} disabled={busy || !name}>
                {busy ? "Creating…" : "Create"}
              </button>
            </div>
          )}
        </div>
      </div>

      <div className="card">
        <div className="card-head">
          All services
          <span className="pill">{rows.length}</span>
        </div>
        <div className="table-wrap">
          {rows.length === 0 ? (
            <div className="empty">No services yet.</div>
          ) : (
            <table>
              <thead>
                <tr>
                  <th>Name</th><th>Running</th><th>Desired</th>
                  <th>Deploy policy</th><th>Circuit breaker</th><th></th>
                </tr>
              </thead>
              <tbody>
                {rows.map(({ service, runningCount }) => (
                  <tr key={service.id}>
                    <td className="mono">{service.name}</td>
                    <td className="num">
                      <span className={`pill ${runningCount >= service.desiredCount ? "ok" : "warn"}`}>
                        {runningCount}
                      </span>
                    </td>
                    <td className="num">{service.desiredCount}</td>
                    <td className="mono muted">
                      min {service.deployment.minimumHealthyPercent}% / max {service.deployment.maximumPercent}%
                    </td>
                    <td>
                      {service.deployment.circuitBreakerEnabled ? (
                        <span className="pill ok">after {service.deployment.circuitBreakerThreshold}</span>
                      ) : (
                        <span className="pill">off</span>
                      )}
                    </td>
                    <td>
                      <Link to={`/services/${service.id}`}>
                        <button className="sm">Open</button>
                      </Link>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      </div>
    </>
  );
}
