"""Forwards mail received by SES for the site's public address.

SES stores each message in S3 and then invokes this function. The message is
re-sent from the site's own address (SES may only send from a verified
domain) with Reply-To set to the original sender.

Environment: BUCKET, PREFIX, FORWARD_TO, FROM_ADDRESS.
"""
import email
import email.policy
import email.utils
import os

import boto3

s3 = boto3.client("s3")
ses = boto3.client("ses")

DROP = ("return-path", "sender", "dkim-signature", "message-id", "reply-to", "from")


def handler(event, _context):
    for record in event["Records"]:
        mail = record["ses"]["mail"]
        verdicts = record["ses"]["receipt"]
        if any(verdicts.get(k, {}).get("status") == "FAIL" for k in ("spamVerdict", "virusVerdict")):
            continue
        raw = s3.get_object(Bucket=os.environ["BUCKET"], Key=os.environ["PREFIX"] + mail["messageId"])["Body"].read()
        msg = email.message_from_bytes(raw, policy=email.policy.SMTP)
        name, addr = email.utils.parseaddr(str(msg.get("From", "")))
        reply_to = str(msg.get("Reply-To", "")) or addr
        for header in DROP:
            del msg[header]
        label = (name or addr or "unknown sender").replace('"', "")
        msg["From"] = email.utils.formataddr((f"{label} via Matchday Heat", os.environ["FROM_ADDRESS"]))
        if reply_to:
            msg["Reply-To"] = reply_to
        ses.send_raw_email(
            Source=os.environ["FROM_ADDRESS"],
            Destinations=[os.environ["FORWARD_TO"]],
            RawMessage={"Data": msg.as_bytes()},
        )
