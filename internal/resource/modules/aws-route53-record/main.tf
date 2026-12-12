terraform {
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 5.0" }
  }
}

variable "name" { type = string }
variable "region" {
  type    = string
  default = "us-east-1"
}
variable "zone" { type = string }
variable "host" { type = string }
variable "targets" { type = list(string) }

provider "aws" { region = var.region }

data "aws_route53_zone" "this" { name = var.zone }

resource "aws_route53_record" "this" {
  zone_id = data.aws_route53_zone.this.zone_id
  name    = var.host
  type    = "A"
  ttl     = 300
  records = var.targets
}

output "fqdn" { value = aws_route53_record.this.fqdn }
