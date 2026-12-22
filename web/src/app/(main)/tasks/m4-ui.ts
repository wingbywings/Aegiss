// M4 is paused. Restoring its UI requires an explicit opt-in at build time.
export const showExternalAgents = process.env.NEXT_PUBLIC_AEGISS_M4_UI === "1";
