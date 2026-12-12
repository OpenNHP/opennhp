["aws_instance.relay_candidate[0]", "aws_security_group.relay_candidate[0]"] as $candidate
| [.resource_changes[] | select(.mode == "managed" and .change.actions != ["no-op"])] as $changes
| if any($changes[]; .address as $address | $candidate | index($address)) then
    if $reviewed != ""
    and ([$changes[].address] | sort) == $candidate
    and all($changes[]; .change.actions == ["create"])
    and all((.output_changes // {})[]; .actions == ["no-op"])
    then "staging" else false end
  else "ordinary" end
