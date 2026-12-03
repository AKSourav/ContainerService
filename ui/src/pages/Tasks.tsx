import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { api, type Task, type TaskDefinition } from "../api";
import { StatePill } from "../components";

export default function Tasks() {
  const [tasks, setTasks] = useState<Task[]>([]);
  const [defs, setDefs] = useState<TaskDefinition[]>([]);
  const [defId, setDefId] = useState("");
  const [showStopped, setShowStopped] = useState(false);
  const [error, setError] = useState("");

  const load = async () => {
    const [t, d] = await Promise.all([api.listTasks(), api.listTaskDefinitions()]);
    setTasks(t.tasks);
    setDefs(d.taskDefinitions);
    if (!defId && d.taskDefinitions.length) setDefId(d.taskDefinitions[0].id);
  };

  useEffect(() => {
    load().catch(() => {});
    const timer = setInterval(() => load().catch(() => {}), 2500);
    return () => clearInterval(timer);
  }, []);

  const visible = showStopped ? tasks : tasks.filter((t) => t.state !== "STOPPED");

  const run = async () => {
    setError("");
    try {
      await api.runTask(defId);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not start the task");
    }
  };

  return (
    <>
      <div className="page-head">
        <div>
          <h2>Tasks</h2>
          <p>One task is one microVM. Standalone runs are not managed by a service.</p>
        </div>
      </div>

      {error && <div className="error">{error}</div>}

      <div className="card">
        <div className="card-head">Run a standalone task</div>
        <div className="card-body">
          {defs.length === 0 ? (
            <div className="empty">
              Register a task definition first — <Link to="/task-definitions">go there</Link>.
            </div>
          ) : (
            <div className="row">
              <label>
                Task definition
                <select value={defId} onChange={(e) => setDefId(e.target.value)}>
                  {defs.map((d) => (
                    <option key={d.id} value={d.id}>{d.family}:{d.revision}</option>
                  ))}
                </select>
              </label>
              <button className="primary" onClick={run}>Run task</button>
            </div>
          )}
        </div>
      </div>

      <div className="card">
        <div className="card-head">
          <span>All tasks</span>
          <label className="inline" style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
            <input
              type="checkbox"
              style={{ width: "auto" }}
              checked={showStopped}
              onChange={(e) => setShowStopped(e.target.checked)}
            />
            show stopped
          </label>
        </div>
        <div className="table-wrap">
          {visible.length === 0 ? (
            <div className="empty">No tasks.</div>
          ) : (
            <table>
              <thead>
                <tr>
                  <th>Task</th><th>State</th><th>Health</th><th>Service</th>
                  <th>Node</th><th>Containers</th><th>Started</th><th></th>
                </tr>
              </thead>
              <tbody>
                {visible.map((t) => (
                  <tr key={t.id}>
                    <td className="mono" style={{ fontSize: 11.5 }}>{t.id}</td>
                    <td><StatePill state={t.state} /></td>
                    <td><StatePill state={t.health} /></td>
                    <td className="mono muted" style={{ fontSize: 11.5 }}>{t.serviceId || "standalone"}</td>
                    <td className="mono muted">{t.nodeId}</td>
                    <td className="num">{(t.containers ?? []).length}</td>
                    <td className="mono muted">{new Date(t.createdAt).toLocaleTimeString()}</td>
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
    </>
  );
}
