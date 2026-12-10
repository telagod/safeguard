---
name: workspace-disk-hygiene
description: Workspace disk and repository clone discipline to prevent redundant multi-GB git clones, full container rootfs extractions, and host disk exhaustion.
---

# Workspace Disk & Clone Hygiene

1. **Prefer API queries or shallow/partial clones over full clones**:
   - Query GitHub/GitLab/registry HTTP APIs first when searching code, trees, or single blobs.
   - When cloning is required, default to `git clone --depth=1 --single-branch`.
   - If full commit history inspection is strictly necessary, use `git clone --filter=blob:none --bare` rather than downloading every historical binary blob upfront.
2. **Reuse shared clones within the task**:
   - Before cloning a repository or fork tree into an intent directory (`i<N>/`), check whether a copy already exists under `/workspace/_cache/<repo>`.
   - Store shared clones under `/workspace/_cache/<repo>` and read from them across intents instead of cloning the same multi-GB repository repeatedly per intent.
3. **Avoid full container rootfs extractions**:
   - For Docker/OCI images, inspect the manifest and config JSON first; only download layers that require inspection.
   - When extracting from a layer tarball, extract only the destination application paths (for example `tar -xf layer.tar app/ etc/`) instead of unpacking full OS directories such as `usr/share/zoneinfo`, and pass `--no-same-owner` to avoid preserving hardlinks or extraneous ownership metadata.
4. **Clean up immediately after distilling facts**:
   - Immediately delete temporary cloned repositories, unpacked layers, and large `tmp*` blobs once distilled results, scripts, and evidence have been written to compact `.txt`/`.json` artifacts and persisted with `record_fact`.
