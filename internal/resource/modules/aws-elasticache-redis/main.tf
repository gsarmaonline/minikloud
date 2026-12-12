terraform {
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 5.0" }
  }
}

variable "name" { type = string }
variable "region" { type = string }
variable "size" { type = string }

provider "aws" { region = var.region }

resource "aws_elasticache_cluster" "this" {
  cluster_id      = var.name
  engine          = "redis"
  node_type       = var.size
  num_cache_nodes = 1
}

output "host" { value = aws_elasticache_cluster.this.cache_nodes[0].address }
output "port" { value = aws_elasticache_cluster.this.cache_nodes[0].port }
