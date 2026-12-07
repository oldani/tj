import { render } from "@solidjs/web";
import { AuthProvider } from "./components/AuthProvider";
import { Layout } from "./components/Layout";
import { Router } from "./routes";
import "./index.css";

render(
  () => (
    <Router>
      {(props) => (
        <AuthProvider>
          <Layout>{props.children}</Layout>
        </AuthProvider>
      )}
    </Router>
  ),
  document.getElementById("app")!,
);
