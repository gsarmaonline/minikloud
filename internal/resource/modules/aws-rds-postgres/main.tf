terraform {
  required_providers {
    aws    = { source = "hashicorp/aws", version = "~> 5.0" }
    random = { source = "hashicorp/random", version = "~> 3.0" }
  }
}

variable "name" { type = string }
variable "region" { type = string }
variable "size" { type = string }
variable "storage_gb" {
  type    = number
  default = 20
}
variable "deletion_protection" {
  type    = bool
  default = true
}
variable "allowed_cidrs" {
  type    = list(string)
  default = []
}

provider "aws" { region = var.region }

data "aws_vpc" "default" { default = true }

resource "aws_security_group" "db" {
  name_prefix = "${var.name}-"
  vpc_id      = data.aws_vpc.default.id
}

resource "aws_vpc_security_group_ingress_rule" "db" {
  for_each          = toset(var.allowed_cidrs)
  security_group_id = aws_security_group.db.id
  cidr_ipv4         = each.value
  ip_protocol       = "tcp"
  from_port         = 5432
  to_port           = 5432
}

resource "random_password" "db" {
  length  = 32
  special = false
}

resource "aws_db_instance" "this" {
  identifier                = var.name
  engine                    = "postgres"
  instance_class            = var.size
  allocated_storage         = var.storage_gb
  storage_type              = "gp3"
  storage_encrypted         = true
  db_name                   = "app"
  username                  = "app"
  password                  = random_password.db.result
  vpc_security_group_ids    = [aws_security_group.db.id]
  publicly_accessible       = true
  backup_retention_period   = 7
  deletion_protection       = var.deletion_protection
  skip_final_snapshot       = false
  final_snapshot_identifier = "${var.name}-final"
}

output "host" { value = aws_db_instance.this.address }
output "port" { value = aws_db_instance.this.port }
output "url" {
  value     = "postgres://app:${random_password.db.result}@${aws_db_instance.this.address}:${aws_db_instance.this.port}/app"
  sensitive = true
}
