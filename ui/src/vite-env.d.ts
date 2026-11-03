/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** `1` starts the MSW mocks (dev and Playwright); never set for production builds. */
  readonly VITE_MSW?: string
}

interface ImportMeta {
  readonly env: ImportMetaEnv
}
