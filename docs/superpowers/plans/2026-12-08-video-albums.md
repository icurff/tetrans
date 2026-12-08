# Video Albums Implementation Plan

**Goal:** Accept multiple image and video URLs and send ordered Telegram albums of at most ten items.

**Architecture:** Persist each group as a queued task with encrypted source URLs; the existing single worker handles groups in order. Upload each item and register it with Telegram, then send the group in one `messages.sendMultiMedia` request. Preserve the existing uncertain-send recovery state to avoid silent duplicates.

**Stack:** Go, gotd/td, SQLite, React.

- [x] Validate URL lists, split them into groups of ten, and persist all groups atomically.
- [x] Prepare and upload each image or video; send one album per group, maintaining topic, rotation, cancellation and error handling.
- [x] Add a multi-line URL input, group progress and requested rotation labels.
- [x] Test chunking, encrypted persistence, album construction and existing workflows; verify a real mixed album in Saved Messages on the updated backend.
