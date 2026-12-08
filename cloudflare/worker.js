export default {
  async email(message, env) {
    if (message.rawSize > 1024 * 1024) {
      message.setReject("Message is too large");
      return;
    }

    const response = await fetch(env.INBOUND_URL, {
      method: "POST",
      redirect: "error",
      headers: {
        Authorization: `Bearer ${env.INBOUND_SECRET}`,
        "Content-Type": "message/rfc822",
        "X-Envelope-To": message.to,
      },
      body: message.raw,
    });

    switch (response.status) {
      case 204:
        return;
      case 404:
        message.setReject("Inbox is unavailable");
        return;
      case 400:
      case 413:
        message.setReject("Message could not be accepted");
        return;
      default:
        throw new Error(`InboxFlit ingest returned HTTP ${response.status}`);
    }
  },
};
