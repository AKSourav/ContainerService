import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { api, type LogLine, type TaskDetail as Detail } from "../api";
import { StatePill } from "../components";

export default function TaskDetail() {
  const { id = "" } = useParams();
  const [detail, setDetail] = useState<Detail | null>(null);
  const [lines, setLines] = useState<LogLine[]>([]);
  const [container, setContainer] = useState("");
  const [command, setCommand] = useState("ls -la /");
  const [output, setOutput] = useState("");
  const [error, setError] = useState("");
  const since = useRef(0);
  const logBox = useRef<HTMLDivElement>(null);

  const load = useCallback(async () => {
    const d = await api.getTask(id);
    setDetail(d);
    setContainer((prev) => prev || d.taskDefinition?.spec.containers[0]?.name || "");

    const { lines: fresh } = await api.logs(id, since.current);
    if (fresh.length) {
      since.current = fresh[fresh.length - 1].id;
      setLines((prev) => [...prev, ...fresh].slice(-800));
    }
  }, [id]);

  useEffect(() => {
    load().catch((e) => setError(e.message));
    const timer = setInterval(() => load().catch(() => {}), 2000);
    return () => clearInterval(timer);
  }, [load]);

  useEffect(() => {
    logBox.current?.scrollTo({ top: logBox.current.scrollHeight });
  }, [lines.length]);

  if (!detail) return <div className="center">Loading task…</div>;

  const { task, taskDefinition, metrics } = detail;

  const runExec = async () => {
    setError("");
    setOutput("running…");
    try {
      const res = await api.exec(id, container, ["/bin/sh", "-c", command]);
      setOutput(
        res.error
          ? `error: ${res.error}\n${res.stderr ?? ""}`
          : `exit ${res.exitCode}\n${res.stdout}${res.stderr}`,
      );
    } catch (err) {
      setOutput("");
      setError(err instanceof Error ? err.message : "Exec failed");
    }
  };

  return (
    <>
      <div className="page-head">
        <div>
          <h2 className="mono" style={{ fontSize: 18 }}>{task.id}</h2>
          <p className="mono">
            {taskDefinition?.family}:{taskDefinition?.revision} · node {task.nodeId}
            {task.ip ? ` · ${task.ip}` : ""}
          </p>
        </div>
        <div className="inline">
          {task.serviceId && (
            <Link to={`/services/${task.serviceId}`}><button>Back to service</button></Link>
          )}
          <button
            className="danger"
            onClick={() => api.stopTask(id).then(load).catch((e) => setError(e.message))}
            disabled={task.state === "STOPPED"}
          >
            Stop task
          </button>
        </div>
      </div>

      {error && <div className="error">{error}</div>}
      {task.stoppedReason && <div className="error">stopped: {task.stoppedReason}</div>}

      <div className="stats">
        <div className="stat">
          <span className="k">State</span>
          <span className="v" style={{ fontSize: 15 }}><StatePill state={task.state} /></span>
        </div>
        <div className="stat">
          <span className="k">Health</span>
          <span className="v" style={{ fontSize: 15 }}><StatePill state={task.health} /></span>
        </div>
        <div className="stat">
          <span className="k">CPU</span>
          <span className="v num">{metrics?.cpuPercent?.toFixed(1) ?? "0.0"}<small>%</small></span>
        </div>
        <div className="stat">
          <span className="k">Memory</span>
          <span className="v num">
            {Math.round((metrics?.memoryBytes ?? 0) / 1024 / 1024)}<small> MiB</small>
          </span>
        </div>
      </div>

      <div className="card">
        <div className="card-head">
          Containers in this microVM
          <span className="pill accent">one sandbox · one network namespace</span>
        </div>
        <div className="table-wrap">
          <table>
            <thead>
              <tr><th>Container</th><th>State</th><th>Image</th><th>Ports</th><th>Volumes</th></tr>
            </thead>
            <tbody>
              {(taskDefinition?.spec.containers ?? []).map((c) => {
                const st = (task.containers ?? []).find((x) => x.name === c.name);
                return (
                  <tr key={c.name}>
                    <td className="mono">
                      {c.name} {c.essential && <span className="pill accent">essential</span>}
                    </td>
                    <td><StatePill state={st?.state ?? "PENDING"} /></td>
                    <td className="mono muted" style={{ fontSize: 11.5 }}>{c.image}</td>
                    <td className="mono">
                      {(c.portMappings ?? []).map((p) => p.containerPort).join(", ") || "—"}
                    </td>
                    <td className="mono" style={{ fontSize: 11.5 }}>
                      {(c.mountPoints ?? []).map((m) => (
                        <div key={m.containerPath}>
                          {m.sourceVolume} → {m.containerPath}{m.readOnly ? " (ro)" : ""}
                        </div>
                      ))}
                      {(c.mountPoints ?? []).length === 0 && "—"}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </div>

      <div className="grid-2">
        <div className="card">
          <div className="card-head">Logs</div>
          <div className="card-body">
            <div className="console" ref={logBox}>
              {lines.length === 0
                ? "waiting for log output…"
                : lines.map((l) => (
                    <div key={l.id}>
                      <span className="t">{new Date(l.at).toLocaleTimeString()} </span>
                      <span className="c">{l.container}</span> {l.line}
                    </div>
                  ))}
            </div>
          </div>
        </div>

        <div className="card">
          <div className="card-head">Exec</div>
          <div className="card-body">
            <div className="row">
              <label>
                Container
                <select value={container} onChange={(e) => setContainer(e.target.value)}>
                  {(taskDefinition?.spec.containers ?? []).map((c) => (
                    <option key={c.name} value={c.name}>{c.name}</option>
                  ))}
                </select>
              </label>
              <label>
                Command
                <input value={command} onChange={(e) => setCommand(e.target.value)} />
              </label>
              <button className="primary" onClick={runExec} disabled={task.state !== "RUNNING"}>
                Run
              </button>
            </div>
            <div className="console" style={{ maxHeight: 300 }}>
              {output || "output appears here"}
            </div>
          </div>
        </div>
      </div>
    </>
  );
}
