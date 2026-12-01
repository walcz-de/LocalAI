+++
disableToc = true
title = "NFON Nia FrontDesk"
description = "Let agents read the Nia FrontDesk AI phone assistants of an NFON cloud PBX. Read only."
weight = 56
keywords = ["nfon", "nia", "frontdesk", "telephony", "add-on"]
+++

Chats and saved agents can read the Nia FrontDesk assistants of an NFON cloud PBX: the knowledge they answer callers from, their greeting and their description.

## At a glance

| Topic | Detail |
|---|---|
| What it adds | A list of the Nia FrontDesk assistants of a K-Account, and for one assistant its knowledge (with its length and the limit of 10000 characters), greeting, description, language and voice. It only reads: it cannot change an assistant or read call transcripts yet. |
| Rate | NFON documents no rate limit, so the add-on sends at most one request per second, never retries on its own, hands a stated limit (429, or 503 with Retry-After) back with its wait, and after NFON refused the key sends nothing with it for 15 minutes, so a wrong key cannot lock the account. |
| Needs | A connection with an API key of the NFON Service Portal API, written `KeyID:Secret`, and the K-Account. NFON issues the key on request. |
| Install | Not in the official library. Build the zip with `make addons-zip ADDON=nfon ADDON_LOCAL_CHECK=1` and install it from the file. |
