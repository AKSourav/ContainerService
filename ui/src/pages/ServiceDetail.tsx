import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { api, type ServiceDetail as Detail, type TaskDefinition } from "../api";
import { StatePill } from "../components";

export default function ServiceDetail() {
  const { id = "" } = useParams();
  const nav = useNavigate();
  const [detail, setDetail] = useState<Detail | null>(null);
  const [defs, setDefs] = useState<TaskDefinition[]>([]);
  const [deployTo, setDeployTo] = useState("");
  const [desired, setDesired] = useState(0);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const load = useCallback(async () => {
    const d = await api.getService(id);
    setDetail(d);
    setDesired((prev) => (prev === 0 ? d.service.desiredCount : prev));
  }, [id]);

  useEffect(() => {
    load().catch((e) => setError(e.message));
    api.listTaskDefinitions().then(({ taskDefinitions }) => {
      setDefs(taskDefinitions);
      if (taskDefinitions.length) setDeployTo(taskDefinitions[taskDefinitions.length - 1].id);
    });
    const timer = setInterval(() => load().catch(() => {}), 2500);
    return () => clearInterval(timer);
  }, [load]);

  if (!detail) return <div className="center">Loading service…</div>;

  const { service, taskDefinition, tasks, deployments } = detail;

  const act = async (fn: () => Promise<unknown>, msg: string) => {
    setError("");
    setNotice("");
    try {
      await fn();
      setNotice(msg);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Action failed");
    }
  };

  return (
    <>
      <div className="page-head">
        <div>
          <h2>{service.name}</h2>
          <p className="mono">
            {taskDefinition?.family}:{taskDefinition?.revision} · {service.id}
          </p>
        </div>
        <div className="inline">
          <Link to="/services"><button>Back</button></Link>
          <button
            className="danger"
            onClick={() =>
              act(async () => {
                await api.deleteService(service.id);
                nav("/services");
              }, "Service deleted")
            }
          >
            Delete service
          </button>
        </div>
      </div>

      {error && <div className="error">{error}</div>}
      {notice && <div className="notice">{notice}</div>}

      <div className="stats">
        <div className="stat">
          <span className="k">Desired</span>
          <span className="v num">{service.desiredCount}</span>
        </div>
        <div className="stat">
          <span className="k">Running</span>
          <span className="v num">{tasks.filter((t) => t.state === "RUNNING").length}</span>
        </div>
        <div className="stat">
          <span className="k">Containers per task</span>
          <span className="v num">{taskDefinition?.spec.containers.length ?? 0}</span>
        </div>
        <div className="stat">
          <span className="k">Deployments</span>
          <span className="v num">{deployments.length}</span>
        </div>
      </div>

      <div className="grid-2">
        <div className="card">
          <div className="card-head">Scale</div>
          <div className="card-body">
            <div className="row">
              <label>
                Desired count
                <input
                  type="number"
                  min={0}
                  value={desired}
                  onChange={(e) => setDesired(Number(e.target.value))}
                />
              </label>
              <button
                className="primary"
                onClick={() => act(() => api.scaleService(service.id, desired), `Scaled to ${desired}`)}
              >
                Apply
              </button>
            </div>
            <p className="muted" style={{ fontSize: 13, margin: 0 }}>
              Each replica is a separate microVM with its own block volumes.
            </p>
          </div>
        </div>

        <div className="card">
          <div className="card-head">Deploy a new revision</div>
          <div className="card-body">
            <div className="row">
              <label>
                Task definition
                <select value={deployTo} onChange={(e) => setDeployTo(e.target.value)}>
                  {defs.map((d) => (
                    <option key={d.id} value={d.id}>{d.family}:{d.revision}</option>
                  ))}
                </select>
              </label>
              <button
                className="primary"
                onClick={() => act(() => api.deployService(service.id, deployTo), "Deployment started")}
              >
                Deploy
              </button>
            </div>
            <p className="muted" style={{ fontSize: 13, margin: 0 }}>
              Rolling update at min {service.deployment.minimumHealthyPercent}% / max{" "}
              {service.deployment.maximumPercent}%. The circuit breaker rolls back after{" "}
              {service.deployment.circuitBreakerThreshold} launch failures.
            </p>
          </div>
        </div>
      </div>

      <div className="card">
        <div className="card-head">Tasks</div>
        <div className="table-wrap">
          {tasks.length === 0 ? (
            <div className="empty">No running tasks.</div>
          ) : (
            <table>
              <thead>
                <tr><th>Task</th><th>State</th><th>Health</th><th>Node</th><th>Containers</th><th></th></tr>
              </thead>
              <tbody>
                {tasks.map((t) => (
                  <tr key={t.id}>
                    <td className="mono" style={{ fontSize: 11.5 }}>{t.id}</td>
                    <td><StatePill state={t.state} /></td>
                    <td><StatePill state={t.health} /></td>
                    <td className="mono muted">{t.nodeId}</td>
                    <td className="mono" style={{ fontSize: 11.5 }}>
                      {(t.containers ?? []).map((c) => (
                        <span key={c.name} className={`pill ${c.state === "RUNNING" ? "ok" : "bad"}`} style={{ marginRight: 4 }}>
                          {c.name}
                        </span>
                      ))}
                    </td>
                    <td>
                      <Link to={`/tasks/${t.id}`}><button className="sm">Inspect</button></Link>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      </div>

      <div className="card">
        <div className="card-head">Deployment history</div>
        <div className="table-wrap">
          {deployments.length === 0 ? (
            <div className="empty">No deployments yet — the service launched at steady state.</div>
          ) : (
            <table>
              <thead>
                <tr><th>Started</th><th>Revision</th><th>State</th><th>Failures</th></tr>
              </thead>
              <tbody>
                {deployments.map((d) => (
                  <tr key={d.id}>
                    <td className="mono muted">{new Date(d.createdAt).toLocaleString()}</td>
                    <td className="mono" style={{ fontSize: 11.5 }}>{d.taskDefinitionId}</td>
                    <td><StatePill state={d.state} /></td>
                    <td className="num">{d.failureCount}</td>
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
