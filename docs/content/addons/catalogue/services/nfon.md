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
| In a chat | Both tools sit behind the tool search (`deferred`): the model finds them with `tool_search` (for example `nfon`) and runs them with `tool_call` under their full names, `addon__nfon__list-frontdesk-assistants` and `addon__nfon__get-frontdesk-assistant`. |
| K-Account | Optional in every call (`resourceOptional`): left out, the host uses the K-Account of the connection; with several NFON connections the model names one and any other is refused. |
| Needs | A connection with an API key of the NFON Service Portal API, written `KeyID:Secret`, and the K-Account. NFON issues the key on request. |
| Install | Not in the official library. Build the zip with `make addons-zip ADDON=nfon ADDON_LOCAL_CHECK=1` and install it from the file. |

## Add the connection

1. Ask NFON for an API key of the NFON Service Portal API for your K-Account. NFON issues it with a Key ID and a Secret.
2. Install the add-on, then open **Connections** in the web UI and choose **New connection** next to **NFON cloud PBX**. The add-on's own page opens.
3. Enter the **K-Account** of your cloud PBX, for example `KABCD`. The page writes it in capitals and refuses anything that is not the letter K, S or C followed by 2 to 15 letters or digits. One connection holds one account.
4. Paste the **Key ID** and the **Secret** into their own fields. The page joins them as `KeyID:Secret`; it refuses a space, a quote or a backslash, and a colon in the Key ID. On an existing connection, leave both fields empty to keep the saved key, or type both to replace it.
5. Save. The connection carries no messages and has no write mode: it only reads.

Check the key before you save. Neither saving nor the **Test** button sends it to NFON: the test only checks that it is written as `KeyID:Secret`. NFON sees the key on the first read of an agent. If NFON refuses it, the add-on sends nothing with that key for 15 minutes, so repeated failed logins cannot lock the account; fix the key and ask again after that time.
