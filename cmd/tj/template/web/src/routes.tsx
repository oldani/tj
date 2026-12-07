import { createRouter } from "@solidjs/router";
import { lazy } from "solid-js";
import Home from "./routes/Home";
import NotFound from "./routes/NotFound";

// Every page of the app. Links are plain <a href>; the router intercepts them.
export const Router = createRouter({
  routes: [
    { path: "/", component: Home },
    { path: "/login", component: lazy(() => import("./routes/Login")) },
    { path: "/register", component: lazy(() => import("./routes/Register")) },
    { path: "*404", component: NotFound },
  ],
});

export const { paths } = Router;
