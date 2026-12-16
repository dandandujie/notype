import { defineConfig } from "mygo-cli";

export default defineConfig({
  name: "NoType",
  identifier: "dev.notype.skydive",
  version: "2.0.0",
  devUrl: "http://localhost:5173",
  devCommand: "npm run dev:web",
  buildCommand: "npm run build:web",
  frontendDist: "dist",
  bindings: "src/mygo.ts",
  out: "build",
});
