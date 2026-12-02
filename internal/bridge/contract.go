// Tool metadata and instructions are ported verbatim from the reference.
package bridge

const instructions = "Messages arrive from Mattermost as <channel source=\"mattermost\" channel_id=\"...\" post_id=\"...\" username=\"...\" ts=\"...\">.\n\nTools available:\n\n- **reply**: respond to an inbound message in its channel. Pass the channel_id from the inbound event meta. Do NOT set root_id (no threading).\n- **post**: proactively post a new message to this server's default channel (the one this MCP server is configured for). Use when you have something to say without an inbound message — e.g., after a heartbeat-triggered task completes, or when the user invokes you from the terminal without a chat context.\n- **react**: add an emoji reaction to an inbound post. Use to silently acknowledge an action (e.g. \"bookmark\" after saving a link) without posting a reply.\n- **history**: read recent messages from this channel to recall earlier conversation (your live context resets periodically, so use this to look back).\n- **search**: keyword-search this channel's history to find when something was discussed.\n\nIf you have nothing meaningful to say, do NOT call either tool — stay silent. Empty messages are rejected. Don't reply to human-to-human conversation that isn't directed at you, and don't confirm successful actions when no confirmation is needed.\n\nRefer to your CLAUDE.md for domain-specific instructions on how to handle messages."

const toolJSON = `[
  {
    "name": "reply",
    "description": "Respond to an inbound Mattermost message in its channel. Use when you have a channel_id from an inbound event.",
    "inputSchema": {
      "type": "object",
      "properties": {
        "channel_id": {
          "type": "string",
          "description": "Channel to reply in (from inbound event meta)"
        },
        "text": {
          "type": "string",
          "description": "Message text to send"
        }
      },
      "required": [
        "channel_id",
        "text"
      ]
    }
  },
  {
    "name": "post",
    "description": "Proactively post a new message to this server's default channel. Use when you have something to say without an inbound message context — e.g., heartbeat-triggered task completion, or terminal-invoked tasks. No channel_id needed.",
    "inputSchema": {
      "type": "object",
      "properties": {
        "text": {
          "type": "string",
          "description": "Message text to send"
        }
      },
      "required": [
        "text"
      ]
    }
  },
  {
    "name": "react",
    "description": "Add an emoji reaction to an inbound Mattermost post. Use to acknowledge a message silently instead of replying. Pass the post_id from the inbound event meta and an emoji name (e.g. \"bookmark\", \"white_check_mark\") without colons.",
    "inputSchema": {
      "type": "object",
      "properties": {
        "post_id": {
          "type": "string",
          "description": "Post to react to (from inbound event meta)"
        },
        "emoji": {
          "type": "string",
          "description": "Emoji name without colons, e.g. \"bookmark\""
        }
      },
      "required": [
        "post_id",
        "emoji"
      ]
    }
  },
  {
    "name": "history",
    "description": "Read recent messages from this channel's history. Use to recall what was discussed earlier — your running chat context resets periodically, so this is how you look back over the conversation. Returns an oldest→newest transcript.",
    "inputSchema": {
      "type": "object",
      "properties": {
        "limit": {
          "type": "number",
          "description": "How many recent messages to fetch (default 50, max 200)"
        }
      }
    }
  },
  {
    "name": "search",
    "description": "Search this channel's history for past messages matching keywords. Use to find when something was discussed (e.g. \"dentist\", \"grocery list\"). Returns matching messages oldest→newest.",
    "inputSchema": {
      "type": "object",
      "properties": {
        "query": {
          "type": "string",
          "description": "Search terms"
        }
      },
      "required": [
        "query"
      ]
    }
  }
]`
