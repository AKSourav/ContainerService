import { BrowserRouter, Navigate, NavLink, Route, Routes, useNavigate } from "react-router-dom";
import { AuthProvider, useAuth } from "./auth";
import Login from "./pages/Login";
import Signup from "./pages/Signup";
import Dashboard from "./pages/Dashboard";
import TaskDefinitions from "./pages/TaskDefinitions";
import Services from "./pages/Services";
import ServiceDetail from "./pages/ServiceDetail";
import TaskDetail from "./pages/TaskDetail";
import Tasks from "./pages/Tasks";
import Settings from "./pages/Settings";

export default function App() {
  return (
    <BrowserRouter>
      <AuthProvider>
        <Routes>
          <Route path="/login" element={<PublicOnly><Login /></PublicOnly>} />
          <Route path="/signup" element={<PublicOnly><Signup /></PublicOnly>} />
          <Route path="/*" element={<Protected><Shell /></Protected>} />
        </Routes>
      </AuthProvider>
    </BrowserRouter>
  );
}

function Protected({ children }: { children: React.ReactNode }) {
  const { me, loading } = useAuth();
  if (loading) return <div className="center">Loading…</div>;
  if (!me) return <Navigate to="/login" replace />;
  return <>{children}</>;
}

function PublicOnly({ children }: { children: React.ReactNode }) {
  const { me, loading } = useAuth();
  if (loading) return <div className="center">Loading…</div>;
  if (me) return <Navigate to="/" replace />;
  return <>{children}</>;
}

function Shell() {
  const { me, logout } = useAuth();
  const nav = useNavigate();

  return (
    <div className="app">
      <header className="topbar">
        <span className="brand">ecs</span>
        <nav>
          <NavLink to="/" end>Overview</NavLink>
          <NavLink to="/task-definitions">Task definitions</NavLink>
          <NavLink to="/services">Services</NavLink>
          <NavLink to="/tasks">Tasks</NavLink>
          <NavLink to="/settings">Settings</NavLink>
        </nav>
        <div className="who">
          <span>{me?.account.email}</span>
          <button
            className="sm"
            onClick={async () => {
              await logout();
              nav("/login");
            }}
          >
            Sign out
          </button>
        </div>
      </header>

      <main className="content">
        <Routes>
          <Route path="/" element={<Dashboard />} />
          <Route path="/task-definitions" element={<TaskDefinitions />} />
          <Route path="/services" element={<Services />} />
          <Route path="/services/:id" element={<ServiceDetail />} />
          <Route path="/tasks" element={<Tasks />} />
          <Route path="/tasks/:id" element={<TaskDetail />} />
          <Route path="/settings" element={<Settings />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </main>
    </div>
  );
}
