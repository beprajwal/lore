---
description: Queue a source-backed note or decision in Lore
---

Use the Lore skill. Resolve executable from LORE_BIN or @LORE_BIN@.
Arguments: $ARGUMENTS
Construct a CaptureRequest with workspace, source content/resource, and evidence-backed records; submit through `record --stdin`. Preserve proposals as proposed; accepted decisions need explicit acceptance evidence and a decision maker. Do not infer acceptance from the user's request to remember something. Explicit withdrawal uses revokes with revoked state and attributable withdrawal evidence. supports targets exactly one matching existing record and adds evidence without accepting proposals; source counts do not prove independence. supports, supersedes and revokes are mutually exclusive and replacements require matching scope. Report a new pending job id or the truthful existing state on duplicate submission. Publication requires processing; a queue receipt is not published knowledge.
