package server

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// ResourceType describes a node kind the canvas palette can offer.
type ResourceType struct {
	Kind        string `json:"kind"`
	Label       string `json:"label"`
	Category    string `json:"category"`
	Description string `json:"description"`
}

var resourceTypes = []ResourceType{
	{Kind: "vpc", Label: "VPC", Category: "network", Description: "Isolated virtual network"},
	{Kind: "subnet", Label: "Subnet", Category: "network", Description: "IP range inside a VPC"},
	{Kind: "eks_cluster", Label: "EKS Cluster", Category: "compute", Description: "Managed Kubernetes control plane"},
	{Kind: "eks_nodegroup", Label: "Node Group", Category: "compute", Description: "Managed worker nodes for an EKS cluster"},
	{Kind: "rds_instance", Label: "RDS Instance", Category: "database", Description: "Managed relational database"},
}

func listResourceTypes(c *gin.Context) {
	c.JSON(http.StatusOK, resourceTypes)
}
