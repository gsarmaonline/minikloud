package cloud

import (
	"fmt"
	"strings"
)

// awsRegion is the region of a cluster's servers: one, because the provider
// block, the VPC and the security group are of one region.
func awsRegion(d Desired) (string, error) {
	region := d.Location
	for _, m := range d.Servers {
		if m.ID != "" && m.Location != "" {
			region = m.Location
			break
		}
	}
	for _, m := range d.Servers {
		if m.Location != "" && m.Location != region {
			return "", fmt.Errorf("the servers of a cluster at AWS are in one region: %s is in %s, and the others in %s", m.Name, m.Location, region)
		}
	}
	if region == "" {
		return "", fmt.Errorf("no region")
	}
	return region, nil
}

// awsHCL is the Terraform for a cluster's servers at AWS: instances in the
// default VPC, and one security group for the cluster. It builds what the
// native driver builds: the newest Canonical Ubuntu 24.04 image for the
// server's architecture, a 40 GB gp3 disk, IMDSv2 only, and the same tags.
//
// The security group's rules are resources of their own, because those that
// let the servers reach each other name the servers' addresses, and the servers
// name the group: rules inside the group would make a cycle.
func awsHCL(d Desired) (string, error) {
	region, err := awsRegion(d)
	if err != nil {
		return "", err
	}
	if d.Import != nil {
		return "", fmt.Errorf("minikloud cannot take over servers at AWS: the security group's rules are separate resources, and it does not import them")
	}
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }

	w("# Written by minikloud for the cluster %s. It is rewritten on every change.\n", hclString(d.Cluster))
	w("# Credentials are read from AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY.\n\n")
	w("terraform {\n  required_providers {\n    aws = {\n      source  = \"hashicorp/aws\"\n      version = \"~> 5.0\"\n    }\n  }\n}\n\n")
	w("provider \"aws\" {\n  region = %s\n}\n\n", hclString(region))

	servers := sortedByName(d.Servers)
	if len(servers) == 0 {
		// Nothing is wanted: whatever the state still holds is destroyed, the
		// group after the servers that use it.
		w("# The cluster has no servers: nothing is declared.\n")
		return b.String(), nil
	}
	w("locals {\n  cluster = %s\n\n  servers = {\n", hclString(d.Cluster))
	for _, m := range servers {
		w("    %s = {\n      size      = %s\n      user_data = %s\n    }\n", hclString(m.Name), hclString(m.Size), hclString(m.UserData))
	}
	w("  }\n  sizes = toset([for s in local.servers : s.size])\n}\n\n")

	w(`data "aws_vpc" "default" {
  default = true
}

data "aws_ec2_instance_type" "size" {
  for_each      = local.sizes
  instance_type = each.key
}

locals {
  arch = { for size, t in data.aws_ec2_instance_type.size : size => contains(t.supported_architectures, "arm64") ? "arm64" : "amd64" }
}

data "aws_ami" "ubuntu" {
  for_each    = toset(values(local.arch))
  most_recent = true
  owners      = [%s]

  filter {
    name   = "name"
    values = ["ubuntu/images/hvm-ssd-gp3/ubuntu-noble-24.04-${each.key}-server-*"]
  }
  filter {
    name   = "state"
    values = ["available"]
  }
}

resource "aws_security_group" "cluster" {
  name        = "minikloud-${local.cluster}"
  description = "minikloud cluster ${local.cluster}"
  vpc_id      = data.aws_vpc.default.id

  tags = {
    Name                = "minikloud-${local.cluster}"
    "minikloud-cluster" = local.cluster
    "managed-by"        = "minikloud"
  }
}

resource "aws_instance" "node" {
  for_each               = local.servers
  ami                    = data.aws_ami.ubuntu[local.arch[each.value.size]].id
  instance_type          = each.value.size
  user_data              = each.value.user_data
  vpc_security_group_ids = [aws_security_group.cluster.id]

  root_block_device {
    volume_size           = %d
    volume_type           = "gp3"
    delete_on_termination = true
    tags = {
      Name                = each.key
      "minikloud-cluster" = local.cluster
      "managed-by"        = "minikloud"
    }
  }

  # IMDSv2 only: a request forwarded to the metadata address by a vulnerable
  # app cannot get the instance's credentials.
  metadata_options {
    http_tokens = "required"
  }

  tags = {
    Name                = each.key
    "minikloud-cluster" = local.cluster
    "managed-by"        = "minikloud"
  }

  lifecycle {
    # A newer image, or a changed boot script, would replace the server, and its
    # data with it.
    ignore_changes = [ami, user_data, user_data_base64, user_data_replace_on_change, root_block_device]
  }
}

resource "aws_vpc_security_group_egress_rule" "all" {
  security_group_id = aws_security_group.cluster.id
  ip_protocol       = "-1"
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_vpc_security_group_ingress_rule" "icmp" {
  security_group_id = aws_security_group.cluster.id
  ip_protocol       = "icmp"
  from_port         = -1
  to_port           = -1
  cidr_ipv4         = "0.0.0.0/0"
}

`, hclString(ubuntuOwner), awsDiskGB)

	ports := func(ps []int) string {
		s := make([]string, len(ps))
		for i, p := range ps {
			s[i] = fmt.Sprint(p)
		}
		return "[" + strings.Join(s, ", ") + "]"
	}
	w(`locals {
  public_ports   = %s
  peer_tcp_ports = %s
  peer_udp_ports = %s

  # One rule for each port and each server's public address: the servers reach
  # each other through them.
  peer_rules = merge(
    { for pair in setproduct(local.peer_tcp_ports, keys(local.servers)) : "tcp-${pair[0]}-${pair[1]}" => { proto = "tcp", port = pair[0], server = pair[1] } },
    { for pair in setproduct(local.peer_udp_ports, keys(local.servers)) : "udp-${pair[0]}-${pair[1]}" => { proto = "udp", port = pair[0], server = pair[1] } },
  )
  self_rules = merge(
    { for p in local.peer_tcp_ports : "tcp-${p}" => { proto = "tcp", port = p } },
    { for p in local.peer_udp_ports : "udp-${p}" => { proto = "udp", port = p } },
  )
}

resource "aws_vpc_security_group_ingress_rule" "public" {
  for_each          = toset([for p in local.public_ports : tostring(p)])
  security_group_id = aws_security_group.cluster.id
  ip_protocol       = "tcp"
  from_port         = tonumber(each.key)
  to_port           = tonumber(each.key)
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_vpc_security_group_ingress_rule" "peer" {
  for_each          = local.peer_rules
  security_group_id = aws_security_group.cluster.id
  ip_protocol       = each.value.proto
  from_port         = each.value.port
  to_port           = each.value.port
  cidr_ipv4         = "${aws_instance.node[each.value.server].public_ip}/32"
}

resource "aws_vpc_security_group_ingress_rule" "self" {
  for_each                     = local.self_rules
  security_group_id            = aws_security_group.cluster.id
  ip_protocol                  = each.value.proto
  from_port                    = each.value.port
  to_port                      = each.value.port
  referenced_security_group_id = aws_security_group.cluster.id
}
`, ports(d.Rules.Public), ports(d.Rules.PeerTCP), ports(d.Rules.PeerUDP))
	return b.String(), nil
}
