import type { RouteDefinition } from "@solidjs/router";
import { httpStatus } from "@solidjs/web";
import { paths } from "../router";

// The catch-all route. httpStatus() is a no-op in the browser and takes
// effect when SSR is enabled.
export const route = {
  preload: () => httpStatus(404),
} satisfies RouteDefinition;

export default function NotFound() {
  return (
    <div>
      <h1 class="text-2xl font-semibold">Page not found</h1>
      <p class="mt-2 text-zinc-600">
        <a href={paths()} class="underline">
          Go home
        </a>
      </p>
    </div>
  );
}
