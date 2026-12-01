+++
disableToc = true
title = "NFON Nia FrontDesk"
description = "Let agents read the Nia FrontDesk AI phone assistants of an NFON cloud PBX, and change their knowledge, greeting or description after you confirm each change."
weight = 56
keywords = ["nfon", "nia", "frontdesk", "telephony", "add-on"]
+++

Chats and saved agents can read the Nia FrontDesk assistants of an NFON cloud PBX: the knowledge they answer callers from, their greeting and their description. A chat can also propose a change to one of those three texts; NFON receives it only after you confirm that one change on its card.

## At a glance

| Topic | Detail |
|---|---|
| What it adds | A list of the Nia FrontDesk assistants of a K-Account; for one assistant its knowledge (with its length and the limit of 10000 characters), greeting, description, language and voice; and `update-frontdesk-assistant`, which changes the knowledge, greeting or description of one assistant after you confirm. It cannot change anything else (name, voice, language, number) and cannot read call transcripts. |
| Changes | Every change waits for your confirmation, one change at a time (see [Changing an assistant](#changing-an-assistant)). The tool declares `approval: "always"` without `approvalOverridable`: no write mode, no setting and no agent skips the card, and a run without you (trigger, schedule, messaging chat) cannot confirm. |
| Limits | Knowledge at most 10000 characters, description at most 2000, greeting at most 2000 (NFON states no greeting limit; the add-on sets this bound). Characters are counted as Unicode code points. A text over its limit, an empty text or one equal to the current text is refused before anything is sent. |
| Rate | NFON documents no rate limit, so the add-on sends at most one request per second, never retries on its own, hands a stated limit (429, or 503 with Retry-After) back with its wait, and after NFON refused the key sends nothing with it for 15 minutes, so a wrong key cannot lock the account. |
| In a chat | All three tools sit behind the tool search (`deferred`): the model finds them with `tool_search` (for example `nfon`) and runs them with `tool_call` under their full names, `addon__nfon__list-frontdesk-assistants`, `addon__nfon__get-frontdesk-assistant` and `addon__nfon__update-frontdesk-assistant`. |
| K-Account | Optional in every call (`resourceOptional`): left out, the host uses the K-Account of the connection; with several NFON connections the model names one and any other is refused. |
| Needs | A connection with an API key of the NFON Service Portal API, written `KeyID:Secret`, and the K-Account. NFON issues the key on request. |
| Install | Not in the official library. Build the zip with `make addons-zip ADDON=nfon ADDON_LOCAL_CHECK=1` and install it from the file. |

## Add the connection

1. Ask NFON for an API key of the NFON Service Portal API for your K-Account. NFON issues it with a Key ID and a Secret.
2. Install the add-on, then open **Connections** in the web UI and choose **New connection** next to **NFON cloud PBX**. The add-on's own page opens.
3. Enter the **K-Account** of your cloud PBX, for example `KABCD`. The page writes it in capitals and refuses anything that is not the letter K, S or C followed by 2 to 15 letters or digits. One connection holds one account.
4. Paste the **Key ID** and the **Secret** into their own fields. The page joins them as `KeyID:Secret`; it refuses a space, a quote or a backslash, and a colon in the Key ID. On an existing connection, leave both fields empty to keep the saved key, or type both to replace it.
5. Choose what the agent may change. **Asks you first** (the default for a new connection) lets a chat propose changes that each wait for your confirmation; **Read only** turns changes off. There is no mode that runs a change without asking. A connection saved with an earlier version of the add-on stays read only until you switch it.
6. Save. The connection carries no messages.

Check the key before you save. Neither saving nor the **Test** button sends it to NFON: the test only checks that it is written as `KeyID:Secret`. NFON sees the key on the first read of an agent. If NFON refuses it, the add-on sends nothing with that key for 15 minutes, so repeated failed logins cannot lock the account; fix the key and ask again after that time.

## Changing an assistant

Every change to an assistant needs your explicit confirmation, one change at a time. For a business whose callers hear the assistant (a pharmacy, a practice, a shop), a confirmed change goes live for the next caller.

1. You ask in a chat, for example "remove the duplicated opening hours from the knowledge of the pharmacy assistant". The skill tells the model to read the assistant first, make the smallest change, say what will change and never invent content.
2. The model calls `update-frontdesk-assistant` with the assistant's `id` and the whole new text of each field that changes. The add-on checks the limits, reads the assistant once and builds the card. Nothing is written.
3. The card in your approvals shows the assistant, and for each text the characters before and after against the limit, the lines that go and come, and the whole new text. Confirm or cancel it there; a chat turn, an agent, a trigger, a scheduled run or a messaging chat cannot confirm it, and the add-on refuses an apply that does not come from a person's browser session.
4. On confirm the add-on reads the assistant again. If anything in it changed since the card was shown, nothing is sent and the card is rejected as stale. Otherwise it sends the whole item as just read with only the confirmed texts replaced (`PUT /api/customers/<K-Account>/targets/frontdesk-services/<id>`, signed with the MD5 and content type of the body), then reads it back.
5. The result says, per text, how many characters NFON stores, a SHA-256 hash, the first and last 80 characters, and whether that is the text that was sent. The full text is not repeated.

A card expires after five minutes. A change is sent at most once: the add-on keeps a journal of applied changes in its data directory, and a repeated confirmation is answered from it. The add-on keeps its pace of one request per second inside a change (read, write, read back), and a 401, 403 or 429 from NFON means nothing was written.
