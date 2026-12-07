import { Loading } from "solid-js";
import { AuthProvider } from "./components/AuthProvider";
import { Layout } from "./components/Layout";
import { Router } from "./router";
import "./App.css";

export default function App() {
  return (
    <Router>
      {(props) => (
        <AuthProvider>
          <Layout>
            <Loading fallback={<p class="text-sm text-zinc-500">Loading…</p>}>
              {props.children}
            </Loading>
          </Layout>
        </AuthProvider>
      )}
    </Router>
  );
}
