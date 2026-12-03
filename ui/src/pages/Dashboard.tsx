import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { api, type EventRow, type Node, type ServiceRow, type Task, type UsageRow } from "../api";
import { useAuth } from "../auth";
import { StatePill } from "../components";

export default function Dashboard() {
  const { me } = useAuth();
  const [services, setServices] = useState<ServiceRow[]>([]);
  const [tasks, setTasks] = useState<Task[]>([]);
  const [events, setEvents] = useState<EventRow[]>([]);
  const [nodes, setNodes] = useState<Node[]>([]);
  const [usage, setUsage] = useState<UsageRow[]>([]);

  useEffect(() => {
    const load = async () => {
      const [s, t, e, n, u] = await Promise.all([
        api.listServices(),
        api.listTasks(),
        api.events(),
        api.nodes(),
        api.usage(),
      ]);
      setServices(s.services);
      setTasks(t.tasks);
      setEvents(e.events);
      setNodes(n.nodes);
      setUsage(u.usage);
    };
    load().catch(() => {});
    const timer = setInterval(() => load().catch(() => {}), 3000);
    return () => clearInterval(timer);
  }, []);

  const running = tasks.filter((t) => t.state === "RUNNING").length;
  const quota = me?.quota;
  const used = me?.usage;

  const totals = usage.reduce<Record<string, number>>((acc, u) => {
    acc[u.metric] = (acc[u.metric] ?? 0) + u.quantity;
    return acc;
  }, {});

  return (
    <>
      <div className="page-head">
        <div>
          <h2>Overview</h2>
          <p>{me?.account.org} — tenant {me?.account.tenantId}</p>
        </div>
        <Link to="/services"><button className="primary">Manage services</button></Link>
      </div>

      <div className="stats">
        <div className="stat">
          <span className="k">Services</span>
          <span className="v num">{services.length}</span>
        </div>
        <div className="stat">
          <span className="k">Running tasks</span>
          <span className="v num">{running}<small> / {used?.tasks ?? 0} active</small></span>
          {quota && (
            <div className="bar">
              <i style={{ width: `${Math.min(100, ((used?.tasks ?? 0) / quota.maxTasks) * 100)}%` }} />
            </div>
          )}
        </div>
        <div className="stat">
          <span className="k">CPU quota</span>
          <span className="v num">{used?.cpu ?? 0}<small> / {quota?.maxCpu ?? 0}</small></span>
          {quota && (
            <div className="bar">
              <i style={{ width: `${Math.min(100, ((used?.cpu ?? 0) / quota.maxCpu) * 100)}%` }} />
            </div>
          )}
        </div>
        <div className="stat">
          <span className="k">Memory quota</span>
          <span className="v num">{used?.memory ?? 0}<small> / {quota?.maxMemory ?? 0} MiB</small></span>
          {quota && (
            <div className="bar">
              <i style={{ width: `${Math.min(100, ((used?.memory ?? 0) / quota.maxMemory) * 100)}%` }} />
            </div>
          )}
        </div>
        <div className="stat">
          <span className="k">vCPU-seconds (7d)</span>
          <span className="v num">{Math.round(totals["vcpu_seconds"] ?? 0)}</span>
        </div>
        <div className="stat">
          <span className="k">GiB-seconds (7d)</span>
          <span className="v num">{Math.round(totals["gib_seconds"] ?? 0)}</span>
        </div>
      </div>

      <div className="grid-2">
        <div className="card">
          <div className="card-head">Services</div>
          <div className="table-wrap">
            {services.length === 0 ? (
              <div className="empty">
                No services yet. <Link to="/task-definitions">Register a task definition</Link> to begin.
              </div>
            ) : (
              <table>
                <thead>
                  <tr><th>Name</th><th>Running</th><th>Desired</th><th></th></tr>
                </thead>
                <tbody>
                  {services.map(({ service, runningCount }) => (
                    <tr key={service.id}>
                      <td className="mono">{service.name}</td>
                      <td className="num">{runningCount}</td>
                      <td className="num">{service.desiredCount}</td>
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

        <div className="card">
          <div className="card-head">Nodes</div>
          <div className="table-wrap">
            {nodes.length === 0 ? (
              <div className="empty">No agent has registered yet.</div>
            ) : (
              <table>
                <thead>
                  <tr><th>Node</th><th>Status</th><th>CPU</th><th>Memory</th></tr>
                </thead>
                <tbody>
                  {nodes.map((n) => (
                    <tr key={n.id}>
                      <td className="mono">{n.id}</td>
                      <td><StatePill state={n.status} /></td>
                      <td className="num">{n.cpuAllocatable}</td>
                      <td className="num">{n.memoryAllocatable} MiB</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </div>
      </div>

      <div className="card">
        <div className="card-head">Recent events</div>
        <div className="table-wrap">
          {events.length === 0 ? (
            <div className="empty">Nothing has happened yet.</div>
          ) : (
            <table>
              <thead>
                <tr><th>Time</th><th>Kind</th><th>Subject</th><th>Message</th></tr>
              </thead>
              <tbody>
                {events.slice(0, 15).map((e) => (
                  <tr key={e.id}>
                    <td className="mono muted">{new Date(e.createdAt).toLocaleTimeString()}</td>
                    <td><EventPill kind={e.kind} /></td>
                    <td className="mono muted">{e.subject}</td>
                    <td>{e.message}</td>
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

function EventPill({ kind }: { kind: string }) {
  const cls = kind.includes("FAILED") || kind.includes("EXCEEDED") || kind.includes("ROLLED_BACK")
    ? "bad"
    : kind.includes("RUNNING") || kind.includes("COMPLETED")
      ? "ok"
      : kind.includes("STOPP")
        ? "warn"
        : "accent";
  return <span className={`pill ${cls}`}>{kind}</span>;
}
