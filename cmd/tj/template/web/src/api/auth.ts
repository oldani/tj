import { api } from "@/api/api";

export type User = {
  id: string;
  name: string;
  email: string;
  createdAt: string;
  updatedAt: string;
};

export const me = () => api<User>("/auth/me", { redirectOn401: false });

export const login = (body: { email: string; password: string }) =>
  api<User>("/auth/login", { method: "POST", body, redirectOn401: false });

export const register = (body: { name: string; email: string; password: string }) =>
  api<User>("/auth/register", { method: "POST", body });

export const logout = () => api<void>("/auth/logout", { method: "POST" });

export function safeNext(next: unknown): string {
  return typeof next === "string" && next.startsWith("/") && !next.startsWith("//") ? next : "/";
}
